package projectinit

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lathe-cli/lathe/internal/testutil"
)

func TestResolveTemplate_RejectsUnsafeURLsAndRefs(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value string
	}{
		{name: "ext remote helper", value: "ext::sh -c id"},
		{name: "ext remote helper with ref", value: "ext::sh -c id#main"},
		{name: "custom remote helper", value: "custom::payload"},
		{name: "leading dash option", value: "--upload-pack=malicious"},
		{name: "unsupported scheme", value: "ftp://example.com/starter.git"},
		{name: "newline control char", value: "https://example.com/starter.git\n"},
		{name: "nul control char", value: "https://example.com/starter.git\x00"},
		{name: "leading dash ssh host", value: "ssh://-oProxyCommand=id/repo"},
		{name: "missing https host", value: "https:///starter.git"},
		{name: "leading dash ref", value: "https://example.com/starter.git#-main"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := resolveTemplate("go", tc.value); err == nil {
				t.Fatalf("resolveTemplate(%q) succeeded, want error", tc.value)
			}
		})
	}
}

func TestResolveTemplate_AcceptsSupportedURLs(t *testing.T) {
	for _, tc := range []struct {
		value    string
		wantRepo string
		wantRef  string
	}{
		{value: "", wantRepo: defaultTemplates["go"], wantRef: "main"},
		{value: "https://github.com/org/starter.git#v1.0.0", wantRepo: "https://github.com/org/starter.git", wantRef: "v1.0.0"},
		{value: "https://user:secret@example.com/starter.git#v1.0.0", wantRepo: "https://user:secret@example.com/starter.git", wantRef: "v1.0.0"},
		{value: "http://example.com/starter.git", wantRepo: "http://example.com/starter.git", wantRef: "main"},
		{value: "ssh://git@example.com/org/starter.git", wantRepo: "ssh://git@example.com/org/starter.git", wantRef: "main"},
		{value: "git://example.com/org/starter.git", wantRepo: "git://example.com/org/starter.git", wantRef: "main"},
		{value: "git@github.com:org/starter.git#v2.0.0", wantRepo: "git@github.com:org/starter.git", wantRef: "v2.0.0"},
		{value: "file:///tmp/starter#v1.0.0", wantRepo: "file:///tmp/starter", wantRef: "v1.0.0"},
		{value: "/tmp/starter", wantRepo: "/tmp/starter", wantRef: "main"},
		{value: "owner/repo", wantRepo: "owner/repo", wantRef: "main"},
	} {
		repo, ref, err := resolveTemplate("go", tc.value)
		testutil.Require(t, err == nil, "resolveTemplate(%q) failed: %v", tc.value, err)
		testutil.Check(t, repo == tc.wantRepo && ref == tc.wantRef, "resolveTemplate(%q) = (%q, %q), want (%q, %q)", tc.value, repo, ref, tc.wantRepo, tc.wantRef)
	}
}

func TestInitRedactsTemplateCredentials(t *testing.T) {
	testutil.IsolateGitConfig(t)
	parent := t.TempDir()
	source := filepath.Join(parent, "template")
	mustMkdirAll(t, filepath.Join(source, "cmd", "appctl"))
	mustWrite(t, filepath.Join(source, "cmd", "appctl", "main.go"), "package main\n")
	mustWrite(t, filepath.Join(source, "README.md"), "# Starter app\n")
	mustWrite(t, filepath.Join(source, "cli.yaml"), "cli:\n  name: appctl\n")
	mustWrite(t, filepath.Join(source, "go.mod"), "module example.com/starter\n\ngo 1.25.7\n")
	mustWrite(t, filepath.Join(source, manifestName), `schema_version: 1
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
	runTestCommand(t, source, "git", "init", "-b", "main")
	runTestCommand(t, source, "git", "config", "user.name", "Lathe Test")
	runTestCommand(t, source, "git", "config", "user.email", "lathe@example.com")
	runTestCommand(t, source, "git", "add", ".")
	runTestCommand(t, source, "git", "commit", "-m", "template")
	runTestCommand(t, source, "git", "tag", "v1.0.0")

	realGit, err := exec.LookPath("git")
	testutil.Require(t, err == nil, "%v", err)

	rawTemplate := "https://synthetic-user:synthetic-pass@example.com/starter.git?token=synthetic-token#v1.0.0"
	secrets := []string{"synthetic-user", "synthetic-pass", "synthetic-token"}

	t.Run("success redacts result and stderr", func(t *testing.T) {
		bin := t.TempDir()
		script := `#!/bin/sh
if [ "$1" = "clone" ]; then
  printf 'Cloning from %s\n' "$LATHE_TEST_RAW_URL" >&2
  exec "$LATHE_TEST_REAL_GIT" clone --filter=blob:none --single-branch --branch "$5" -- "$LATHE_TEST_LOCAL_REPO" "$8"
fi
exec "$LATHE_TEST_REAL_GIT" "$@"
`
		mustWrite(t, filepath.Join(bin, "git"), script)
		testutil.NoError(t, os.Chmod(filepath.Join(bin, "git"), 0o755))
		t.Setenv("LATHE_TEST_REAL_GIT", realGit)
		t.Setenv("LATHE_TEST_LOCAL_REPO", source)
		t.Setenv("LATHE_TEST_RAW_URL", strings.TrimSuffix(rawTemplate, "#v1.0.0"))
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

		var stderr bytes.Buffer
		target := filepath.Join(t.TempDir(), "acme")
		result, err := Init(Options{
			Target:        target,
			Language:      "go",
			Template:      rawTemplate,
			AppName:       "Acme",
			CLIName:       "acmectl",
			GoModule:      "example.com/acme",
			License:       "none",
			LicenseHolder: "Acme contributors",
			LatheVersion:  "v1.2.3",
			Stderr:        &stderr,
			Bootstrap: func(root string, _ io.Writer) error {
				return os.MkdirAll(filepath.Join(root, "internal", "generated"), 0o755)
			},
		})
		testutil.Require(t, err == nil, "%v", err)
		testutil.Check(t, result.Template.Repo == "https://example.com/starter.git", "result.Template.Repo = %q, want redacted URL", result.Template.Repo)
		combined := result.Template.Repo + "\n" + stderr.String()
		for _, secret := range secrets {
			testutil.Check(t, !strings.Contains(combined, secret), "output leaked %q: %s", secret, combined)
		}
	})

	t.Run("clone failure redacts error and stderr", func(t *testing.T) {
		bin := t.TempDir()
		script := `#!/bin/sh
if [ "$1" = "clone" ]; then
  printf "fatal: repository '%s/' not found\n" "$LATHE_TEST_RAW_URL" >&2
  exit 128
fi
exec "$LATHE_TEST_REAL_GIT" "$@"
`
		mustWrite(t, filepath.Join(bin, "git"), script)
		testutil.NoError(t, os.Chmod(filepath.Join(bin, "git"), 0o755))
		t.Setenv("LATHE_TEST_REAL_GIT", realGit)
		t.Setenv("LATHE_TEST_RAW_URL", strings.TrimSuffix(rawTemplate, "#v1.0.0"))
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

		var stderr bytes.Buffer
		target := filepath.Join(t.TempDir(), "acme")
		_, err := Init(Options{
			Target:        target,
			Language:      "go",
			Template:      rawTemplate,
			AppName:       "Acme",
			CLIName:       "acmectl",
			GoModule:      "example.com/acme",
			License:       "none",
			LicenseHolder: "Acme contributors",
			LatheVersion:  "v1.2.3",
			Stderr:        &stderr,
			Bootstrap:     func(string, io.Writer) error { return nil },
		})
		testutil.Require(t, err != nil, "expected clone error")
		combined := err.Error() + "\n" + stderr.String()
		for _, secret := range secrets {
			testutil.Check(t, !strings.Contains(combined, secret), "clone failure leaked %q: %s", secret, combined)
		}
	})
}

func TestRedactTemplateOutput_SinglePassDoesNotAmplifyPlaceholder(t *testing.T) {
	rawShort := "https://a:s3cr3t@127.0.0.1:1/repo.git?k1=e&k2=d&k3=t&k4=r"
	displayShort := sanitizeTemplateRepo(rawShort)
	sample := "Cloning into '/tmp/acme'...\nfatal: unable to access '" + rawShort + "/': s3cr3t rejected\n"
	got := redactTemplateOutput(sample, rawShort, displayShort)
	testutil.Check(t, strings.Contains(got, "Cloning into '/tmp/acme'..."), "short secrets garbled clone output: %q", got)
	testutil.Check(t, strings.Contains(got, "fatal: unable to access 'https://127.0.0.1:1/repo.git/': [redacted] rejected"), "unexpected redacted output: %q", got)
	testutil.Check(t, !strings.Contains(got, "s3cr3t"), "leaked password: %q", got)

	rawOverlap := "https://red:acted@example.com/repo.git?p=redact&q=redacted"
	displayOverlap := sanitizeTemplateRepo(rawOverlap)
	overlapSample := "error: red acted redact redacted " + rawOverlap + "\n"
	gotOverlap := redactTemplateOutput(overlapSample, rawOverlap, displayOverlap)
	testutil.Check(t, gotOverlap == "error: [redacted] [redacted] [redacted] [redacted] https://example.com/repo.git\n", "nested redaction occurred: %q", gotOverlap)
}
