package lathecmd

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lathe-cli/lathe/internal/projectinit"
	"github.com/lathe-cli/lathe/internal/testutil"
)

func TestInitRequiresLanguageOutsideTerminal(t *testing.T) {
	var output bytes.Buffer
	err := runInit([]string{"acme"}, strings.NewReader(""), false, &output, &output)
	testutil.Require(t, err != nil && strings.Contains(err.Error(), "--language"), "error = %v", err)
}

func TestInitAcceptsFlagsAfterTargetDirectory(t *testing.T) {
	t.Setenv("LATHE_INIT_VERSION", "v1.2.3")
	var output bytes.Buffer
	err := runInit([]string{"acme", "--language", "invalid"}, strings.NewReader(""), false, &output, &output)
	testutil.Require(t, err != nil && strings.Contains(err.Error(), `unsupported language "invalid"`), "error = %v", err)
}

func TestResolveInitVersionUsesBuildModuleVersion(t *testing.T) {
	got, err := resolveInitVersion("dev", "v0.4.5-0.20260720030934-ae4fa788b533+dirty", "")
	testutil.Require(t, err == nil, "%v", err)
	testutil.Require(t, got == "v0.4.5-0.20260720030934-ae4fa788b533", "version = %q", got)
}

func TestInitPromptsForTargetDirectoryInTerminal(t *testing.T) {
	t.Setenv("LATHE_INIT_VERSION", "v1.2.3")
	var output bytes.Buffer
	err := runInit([]string{"--language", "invalid"}, strings.NewReader("acme\n"), true, &output, &output)
	testutil.Require(t, err != nil && strings.Contains(err.Error(), `unsupported language "invalid"`), "error = %v", err)
	if !strings.Contains(output.String(), "Target directory [my-app]:") {
		t.Fatalf("output = %q", output.String())
	}
}

func TestInitSelectsLanguageInTerminal(t *testing.T) {
	t.Setenv("LATHE_INIT_VERSION", "v1.2.3")
	var output bytes.Buffer
	err := runInit([]string{
		"--app-name", "Acme",
		"--cli-name", "acmectl",
		"--go-module", "example.com/acme",
		"--license", "none",
	}, strings.NewReader(".\n2\n"), true, &output, &output)
	testutil.Require(t, err != nil && strings.Contains(err.Error(), "target already exists"), "error = %v", err)
	for _, want := range []string{"Select language:", "1) Node.js", "2) Go", "3) Python", "4) Rust"} {
		if !strings.Contains(output.String(), want) {
			t.Fatalf("output missing %q: %q", want, output.String())
		}
	}
}

func TestResolveInitVersionAddsVPrefixToReleaseStamp(t *testing.T) {
	got, err := resolveInitVersion("0.5.0", "", "")
	testutil.Require(t, err == nil, "%v", err)
	testutil.Require(t, got == "v0.5.0", "version = %q, want v0.5.0", got)
}

func TestInitRejectsUnsafeTemplateURL(t *testing.T) {
	t.Setenv("LATHE_INIT_VERSION", "v1.2.3")
	var stdout, stderr bytes.Buffer
	target := t.TempDir() + "/acme"
	err := runInit([]string{target, "--language", "go", "--template", "ext::sh -c id"}, strings.NewReader(""), false, &stdout, &stderr)
	testutil.Require(t, err != nil, "expected unsafe template URL to be rejected")
	testutil.Check(t, strings.Contains(err.Error(), "remote helper"), "error = %v, want remote helper rejection", err)
}

func TestInitRedactsTemplateCredentialsInOutput(t *testing.T) {
	testutil.IsolateGitConfig(t)
	t.Setenv("LATHE_INIT_VERSION", "v1.2.3")
	realGit, err := exec.LookPath("git")
	testutil.Require(t, err == nil, "%v", err)

	source := filepath.Join(t.TempDir(), "template")
	writeCodegenFile(t, filepath.Join(source, "cmd", "appctl", "main.go"), "package main\n")
	writeCodegenFile(t, filepath.Join(source, "README.md"), "# Starter app\n")
	writeCodegenFile(t, filepath.Join(source, "cli.yaml"), "cli:\n  name: appctl\n")
	writeCodegenFile(t, filepath.Join(source, "go.mod"), "module example.com/starter\n\ngo 1.25.7\n")
	writeCodegenFile(t, filepath.Join(source, ".lathe-template.yaml"), `schema_version: 1
language: go
defaults:
  app_name: Starter app
  cli_name: appctl
  go_module: example.com/starter
  lathe_version: v0.4.4
replacements:
  - variable: app_name
    files: [README.md]
  - variable: cli_name
    files: [cli.yaml]
  - variable: go_module
    files: [go.mod]
renames:
  - from: cmd/appctl
    variable: cli_name
generated: [internal/generated]
cleanup: [.cache]
check_profile: make
`)
	runGit(t, source, "init", "-b", "main")
	runGit(t, source, "add", ".")
	runGit(t, source, "-c", "user.name=Lathe", "-c", "user.email=lathe@example.com", "commit", "-m", "template")
	runGit(t, source, "tag", "v1.0.0")

	rawTemplate := "https://synthetic-user:synthetic-pass@example.com/starter.git?token=synthetic-token#v1.0.0"
	secrets := []string{"synthetic-user", "synthetic-pass", "synthetic-token"}

	bin := t.TempDir()
	gitScript := `#!/bin/sh
if [ "$1" = "clone" ]; then
  printf 'Cloning from %s\n' "$LATHE_TEST_RAW_URL" >&2
  exec "$LATHE_TEST_REAL_GIT" clone --filter=blob:none --single-branch --branch "$5" -- "$LATHE_TEST_LOCAL_REPO" "$8"
fi
exec "$LATHE_TEST_REAL_GIT" "$@"
`
	writeCodegenFile(t, filepath.Join(bin, "git"), gitScript)
	testutil.NoError(t, os.Chmod(filepath.Join(bin, "git"), 0o755))
	t.Setenv("LATHE_TEST_REAL_GIT", realGit)
	t.Setenv("LATHE_TEST_LOCAL_REPO", source)
	t.Setenv("LATHE_TEST_RAW_URL", strings.TrimSuffix(rawTemplate, "#v1.0.0"))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	for _, jsonFlag := range []bool{false, true} {
		name := "text"
		if jsonFlag {
			name = "json"
		}
		t.Run(name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			target := filepath.Join(t.TempDir(), "acme")
			args := []string{target, "--language", "go", "--template", rawTemplate, "--license", "none"}
			if jsonFlag {
				args = append(args, "--json")
			}
			err := runInitWithBootstrap(args, strings.NewReader(""), false, &stdout, &stderr, func(root string, _ io.Writer) error {
				return os.MkdirAll(filepath.Join(root, "internal", "generated"), 0o755)
			})
			testutil.Require(t, err == nil, "%v", err)
			if jsonFlag {
				var decoded projectinit.Result
				testutil.NoError(t, json.Unmarshal(stdout.Bytes(), &decoded))
				testutil.Check(t, decoded.Template.Repo == "https://example.com/starter.git", "json repo = %q", decoded.Template.Repo)
			} else {
				testutil.Check(t, strings.Contains(stdout.String(), "Template: https://example.com/starter.git#v1.0.0"), "stdout = %q", stdout.String())
			}
			combined := stdout.String() + "\n" + stderr.String()
			for _, secret := range secrets {
				testutil.Check(t, !strings.Contains(combined, secret), "output leaked %q: %s", secret, combined)
			}
		})
	}
}
