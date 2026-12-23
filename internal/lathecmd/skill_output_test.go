package lathecmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	kitup "github.com/lathe-cli/kitup/go"
	"github.com/lathe-cli/lathe/internal/testutil"
)

func TestRun_CodegenSubcommandGeneratesSkillDirectoryByDefault(t *testing.T) {
	t.Chdir(t.TempDir())
	seedCodegenProject(t, true)

	testutil.NoError(t, Run([]string{"codegen", "-sources", "specs/sources.yaml", "-cache", ".cache"}))

	for _, path := range []string{
		"internal/generated/acme/acme_gen.go",
		"internal/generated/modules_gen.go",
		"skills/acmectl/SKILL.md",
		"skills/acmectl/agents/openai.yaml",
		"skills/acmectl/references/catalog.md",
		"skills/acmectl/references/modules/acme.md",
	} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("expected %s: %v", path, err)
		}
	}

	skill := readCodegenFile(t, "skills/acmectl/SKILL.md")
	testutil.Require(t, strings.Contains(skill, "acmectl search \"<intent>\" --json"), "skill missing search workflow:\n%s", skill)
	modulesGen := readCodegenFile(t, "internal/generated/modules_gen.go")
	testutil.Require(t, strings.Contains(modulesGen, "acme.MountFlat(root)"), "single-module default should flat mount:\n%s", modulesGen)
	module := readCodegenFile(t, "skills/acmectl/references/modules/acme.md")
	testutil.Require(t, strings.Contains(module, "Resolved SHA: `0000000000000000000000000000000000000000`"), "module reference missing resolved SHA:\n%s", module)
	testutil.Require(t, strings.Contains(module, "`acmectl users list`"), "module reference should use flat command path:\n%s", module)
}

func TestRunCodegen_UsesSkillConfigFromManifest(t *testing.T) {
	t.Chdir(t.TempDir())
	seedCodegenProject(t, true)
	writeCodegenFile(t, "cli.yaml", `cli:
  name: acmectl
  short: Acme CLI
skill:
  root: agent-skills
  include: internal/skill-include
`)
	writeCodegenFile(t, "internal/skill-include/SKILL.md", "## Local guidance\n\nUse the team runbook.\n")

	testutil.NoError(t, runTestCodegen())

	skill := readCodegenFile(t, "agent-skills/acmectl/SKILL.md")
	testutil.Require(t, strings.Contains(skill, "Use the team runbook."), "skill missing include guidance:\n%s", skill)
	if _, err := os.Stat("skills"); !os.IsNotExist(err) {
		t.Fatalf("default skills directory should not be used, stat err = %v", err)
	}
}

func setupSkillBundleProject(t *testing.T, workspace bool) string {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	seedCodegenProject(t, true)
	writeCodegenFile(t, "cli.yaml", `cli:
  name: acmectl
  short: Acme CLI
skill:
  bundle: true
`)
	logPath := filepath.Join(dir, "go-args.txt")
	bin := filepath.Join(dir, "bin")
	testutil.NoError(t, os.MkdirAll(bin, 0o755))
	goScript := filepath.Join(bin, "go")
	script := "#!/bin/sh\n"
	if workspace {
		script += "if [ \"$1\" = env ]; then echo /work/go.work; exit 0; fi\n"
	}
	script += "printf '%s\\n' \"$*\" > " + strconv.Quote(logPath) + "\n"
	testutil.NoError(t, os.WriteFile(goScript, []byte(script), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return logPath
}

func TestRunCodegen_SkillBundleGeneratesEmbedAndTidiesDeps(t *testing.T) {
	logPath := setupSkillBundleProject(t, false)

	var out bytes.Buffer
	testutil.NoError(t, RunCodegen([]string{"-sources", "specs/sources.yaml", "-cache", ".cache"}, &out))

	for _, path := range []string{
		"internal/generated/skillbundle/skillbundle_gen.go",
		"internal/generated/skillbundle/acmectl/SKILL.md",
		"internal/generated/skillbundle/acmectl/agents/openai.yaml",
	} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("expected %s: %v", path, err)
		}
	}
	if _, err := os.Stat("internal/generated/skillbundle/acmectl/.lathe-skill"); !os.IsNotExist(err) {
		t.Fatalf("bundle should not include skill owner file, stat err = %v", err)
	}
	modulesGen := readCodegenFile(t, "internal/generated/modules_gen.go")
	for _, want := range []string{
		`func Mount(root *cobra.Command) error`,
		`lathebundle.Mount(root, lathegeneratedskillbundle.FS, lathegeneratedskillbundle.Root)`,
	} {
		testutil.Require(t, strings.Contains(modulesGen, want), "modules_gen.go missing %q:\n%s", want, modulesGen)
	}
	args := readCodegenFile(t, logPath)
	wantArgs := "mod tidy\n"
	testutil.Require(t, args == wantArgs, "go args = %q, want %q", args, wantArgs)
	if !strings.Contains(out.String(), "go "+strings.TrimSpace(wantArgs)) {
		t.Fatalf("output missing go mod tidy command:\n%s", out.String())
	}
}

func TestRunCodegen_BundledSkillNames(t *testing.T) {
	for _, name := range []string{"null", strings.Repeat("a", 64)} {
		t.Run(name, func(t *testing.T) {
			setupSkillBundleProject(t, true)
			writeCodegenFile(t, "cli.yaml", "cli: {name: "+name+"__}\nskill: {bundle: true}\n")
			testutil.NoError(t, runTestCodegen())

			dir := filepath.Join("internal/generated/skillbundle", name)
			info := kitup.ValidateSkillBundle(kitup.DirectoryBundle(dir))
			testutil.Require(t, info.Valid && info.SkillName == name, "invalid bundled Skill: %+v", info)
		})
	}
}

func TestRunCodegen_RejectsLongBundledSkillNameBeforeWriting(t *testing.T) {
	setupSkillBundleProject(t, true)
	writeCodegenFile(t, "cli.yaml", "cli: {name: "+strings.Repeat("a", 65)+"}\nskill: {bundle: true}\n")
	testutil.Require(t, runTestCodegen() != nil, "expected an overlong bundled Skill name to fail")
	if _, err := os.Stat("internal/generated"); !os.IsNotExist(err) {
		t.Fatalf("codegen wrote output before rejecting the Skill name: %v", err)
	}
}

func TestRunCodegen_SkillBundleSkipsTidyInWorkspace(t *testing.T) {
	logPath := setupSkillBundleProject(t, true)

	var out bytes.Buffer
	testutil.NoError(t, RunCodegen([]string{"-sources", "specs/sources.yaml", "-cache", ".cache"}, &out))

	_, err := os.Stat(logPath)
	testutil.Require(t, os.IsNotExist(err), "go mod tidy ran in workspace mode, stat err = %v", err)
}

func TestRunCodegen_SkillFlagsOverrideManifestConfig(t *testing.T) {
	t.Chdir(t.TempDir())
	seedCodegenProject(t, true)
	writeCodegenFile(t, "cli.yaml", `cli:
  name: acmectl
  short: Acme CLI
skill:
  root: yaml-skills
  include: internal/missing-yaml-include
`)
	writeCodegenFile(t, "internal/flag-include/SKILL.md", "## Flag guidance\n\nUse the flag include.\n")

	err := RunCodegen([]string{
		"-sources", "specs/sources.yaml",
		"-cache", ".cache",
		"-skill-root", "flag-skills",
		"-skill-include", "internal/flag-include",
	}, &bytes.Buffer{})
	testutil.Require(t, err == nil, "run: %v", err)

	skill := readCodegenFile(t, "flag-skills/acmectl/SKILL.md")
	testutil.Require(t, strings.Contains(skill, "Use the flag include."), "skill missing flag include guidance:\n%s", skill)
	if _, err := os.Stat("yaml-skills"); !os.IsNotExist(err) {
		t.Fatalf("yaml skill root should not be used, stat err = %v", err)
	}
}

func TestRunCodegen_MissingSkillIncludeFailsBeforeWriting(t *testing.T) {
	t.Chdir(t.TempDir())
	seedCodegenProject(t, true)
	writeCodegenFile(t, "cli.yaml", `cli:
  name: acmectl
  short: Acme CLI
skill:
  include: internal/does-not-exist
`)

	err := runTestCodegen()
	testutil.Require(t, err != nil, "expected missing skill include error")
	testutil.Require(t, strings.Contains(err.Error(), "does not exist"), "unexpected error: %v", err)
	if _, err := os.Stat("internal/generated"); !os.IsNotExist(err) {
		t.Fatalf("codegen should fail before writing generated code, stat err = %v", err)
	}
}

func TestRunCodegen_RejectsSkillIncludeInsideSkillRootBeforeWriting(t *testing.T) {
	t.Chdir(t.TempDir())
	seedCodegenProject(t, true)
	writeCodegenFile(t, "skills/include/SKILL.md", "blocked\n")

	err := RunCodegen([]string{
		"-sources", "specs/sources.yaml",
		"-cache", ".cache",
		"-skill-include", "skills/include",
	}, &bytes.Buffer{})
	testutil.Require(t, err != nil, "expected skill include overlap error")
	testutil.Require(t, strings.Contains(err.Error(), "must be outside skill root"), "unexpected error: %v", err)
	if _, err := os.Stat("internal/generated"); !os.IsNotExist(err) {
		t.Fatalf("codegen should fail before writing generated code, stat err = %v", err)
	}
}

func TestRunCodegen_SkillRootEmptyDisablesSkillGeneration(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	seedCodegenProject(t, false)

	testutil.NoError(t, RunCodegen([]string{"-sources", "specs/sources.yaml", "-cache", ".cache", "-skill-root", ""}, &bytes.Buffer{}))
	if _, err := os.Stat("skills"); !os.IsNotExist(err) {
		t.Fatalf("skills directory should not exist, stat err = %v", err)
	}
}

func TestRunCodegen_MissingManifestFailsWhenSkillEnabled(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	seedCodegenProject(t, false)

	err := runTestCodegen()
	testutil.Require(t, err != nil, "expected missing manifest error")
	testutil.Require(t, strings.Contains(err.Error(), "cli.yaml"), "error should mention cli.yaml, got %v", err)
}

func TestRunCodegen_RejectsUnsafeSkillRootBeforeDeleting(t *testing.T) {
	t.Chdir(t.TempDir())
	seedCodegenProject(t, true)
	writeCodegenFile(t, "cli.yaml", "cli:\n  name: internal\n  short: Internal CLI\n")
	writeCodegenFile(t, "internal/sentinel.txt", "keep")

	err := RunCodegen([]string{"-sources", "specs/sources.yaml", "-cache", ".cache", "-skill-root", "."}, &bytes.Buffer{})
	testutil.Require(t, err != nil, "expected unsafe skill root error")
	testutil.Require(t, strings.Contains(err.Error(), "invalid skill root"), "unexpected error: %v", err)
	if got := readCodegenFile(t, "internal/sentinel.txt"); got != "keep" {
		t.Fatalf("sentinel was changed: %q", got)
	}
	if _, err := os.Stat("internal/generated"); !os.IsNotExist(err) {
		t.Fatalf("codegen should fail before writing generated code, stat err = %v", err)
	}
}

func TestSkillOutputDirRejectsUnsafeRoots(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	for _, root := range []string{".", "..", string(filepath.Separator), "../skills"} {
		if _, err := skillOutputDir(root, "acmectl"); err == nil {
			t.Fatalf("expected %q to be rejected", root)
		}
	}
}

func TestSkillOutputDirRejectsSymlinks(t *testing.T) {
	t.Run("root symlink", func(t *testing.T) {
		outside := t.TempDir()
		t.Chdir(t.TempDir())
		testutil.NoError(t, os.Symlink(outside, "skills"))
		_, err := skillOutputDir("skills", "acmectl")
		testutil.Require(t, err != nil, "expected symlinked skill root to be rejected")
	})

	t.Run("nested parent symlink", func(t *testing.T) {
		outside := t.TempDir()
		t.Chdir(t.TempDir())
		testutil.NoError(t, os.MkdirAll("custom", 0o755))
		testutil.NoError(t, os.Symlink(outside, filepath.Join("custom", "skills")))
		_, err := skillOutputDir(filepath.Join("custom", "skills"), "acmectl")
		testutil.Require(t, err != nil, "expected nested symlinked skill root to be rejected")
	})

	t.Run("target directory symlink", func(t *testing.T) {
		outside := t.TempDir()
		t.Chdir(t.TempDir())
		testutil.NoError(t, os.MkdirAll("skills", 0o755))
		testutil.NoError(t, os.Symlink(outside, filepath.Join("skills", "acmectl")))
		_, err := skillOutputDir("skills", "acmectl")
		testutil.Require(t, err != nil, "expected symlinked skill target directory to be rejected")
	})
}

func TestRunCodegen_RejectsSkillOutputSymlinks(t *testing.T) {
	for _, tc := range []struct {
		name      string
		skillRoot string
		setup     func(t *testing.T, outside string) (canary string, wantEntries int)
	}{
		{
			name:      "skills symlink missing child",
			skillRoot: "skills",
			setup: func(t *testing.T, outside string) (string, int) {
				testutil.NoError(t, os.Symlink(outside, "skills"))
				return "", 0
			},
		},
		{
			name:      "skills symlink existing owned child",
			skillRoot: "skills",
			setup: func(t *testing.T, outside string) (string, int) {
				child := filepath.Join(outside, "acmectl")
				testutil.NoError(t, os.MkdirAll(child, 0o755))
				testutil.NoError(t, os.WriteFile(filepath.Join(child, ".lathe-skill"), []byte("owned\n"), 0o644))
				canary := filepath.Join(child, "canary.txt")
				testutil.NoError(t, os.WriteFile(canary, []byte("keep"), 0o644))
				testutil.NoError(t, os.Symlink(outside, "skills"))
				return canary, 1
			},
		},
		{
			name:      "custom nested skills symlink",
			skillRoot: filepath.Join("custom", "skills"),
			setup: func(t *testing.T, outside string) (string, int) {
				testutil.NoError(t, os.Symlink(outside, "custom"))
				return "", 0
			},
		},
		{
			name:      "target directory symlink",
			skillRoot: "skills",
			setup: func(t *testing.T, outside string) (string, int) {
				testutil.NoError(t, os.MkdirAll("skills", 0o755))
				testutil.NoError(t, os.WriteFile(filepath.Join(outside, ".lathe-skill"), []byte("owned\n"), 0o644))
				canary := filepath.Join(outside, "canary.txt")
				testutil.NoError(t, os.WriteFile(canary, []byte("keep"), 0o644))
				testutil.NoError(t, os.Symlink(outside, filepath.Join("skills", "acmectl")))
				return canary, 2
			},
		},
		{
			name:      "owner marker symlink",
			skillRoot: "skills",
			setup: func(t *testing.T, outside string) (string, int) {
				target := filepath.Join("skills", "acmectl")
				testutil.NoError(t, os.MkdirAll(target, 0o755))
				marker := filepath.Join(outside, "marker.txt")
				testutil.NoError(t, os.WriteFile(marker, []byte("external"), 0o644))
				testutil.NoError(t, os.Symlink(marker, filepath.Join(target, ".lathe-skill")))
				canary := filepath.Join(target, "local-canary.txt")
				testutil.NoError(t, os.WriteFile(canary, []byte("keep"), 0o644))
				return canary, 1
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			outside := t.TempDir()
			t.Chdir(t.TempDir())
			seedCodegenProject(t, true)
			canary, wantEntries := tc.setup(t, outside)

			err := RunCodegen([]string{"-sources", "specs/sources.yaml", "-cache", ".cache", "-skill-root", tc.skillRoot}, &bytes.Buffer{})
			testutil.Require(t, err != nil, "expected codegen to reject %s", tc.name)

			entries, readErr := os.ReadDir(outside)
			testutil.NoError(t, readErr)
			testutil.Require(t, len(entries) == wantEntries, "outside directory modified: got %d entries, want %d", len(entries), wantEntries)
			if canary != "" {
				data, readErr := os.ReadFile(canary)
				testutil.NoError(t, readErr)
				testutil.Require(t, string(data) == "keep", "canary changed: %q", string(data))
			}
			if _, statErr := os.Stat("internal/generated"); !os.IsNotExist(statErr) {
				t.Fatalf("codegen wrote generated Go files before rejecting symlink: %v", statErr)
			}
		})
	}
}

func TestCodegenRejectsUnknownManifestFields(t *testing.T) {
	for _, input := range []string{
		"cli: {name: demo}\nunknown: true\n",
		"cli: {name: demo, host_en: DEMO_HOST}\n",
		"cli: {name: demo}\nauth: {unknown: true}\n",
		"cli: {name: demo}\ncontexts: {workspace: {unknown: true}}\n",
		"cli: {name: demo}\nupdate: {github: {owner: demo, repo: demo, asset: demo, unknown: true}}\n",
		"cli: {name: demo}\nskill: {bundel: true}\n",
		"cli: {name: demo}\nworkflow: {commands: [{use: probe, steps: [{id: get, uses: get}], unknown: true}]}\n",
		"cli: {name: demo}\nworkflow: {commands: [{use: probe, steps: [{id: get, uses: get, when: [{value: x, operator: in, values: [1.0], unknown: true}]}]}]}\n",
	} {
		path := filepath.Join(t.TempDir(), "cli.yaml")
		testutil.NoError(t, os.WriteFile(path, []byte(input), 0o600))
		if _, _, _, err := loadCodegenManifest(path); err == nil {
			t.Errorf("accepted unknown field in %s", input)
		}
	}
}
