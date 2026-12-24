package render

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/lathe-cli/lathe/internal/overlay"
	"github.com/lathe-cli/lathe/pkg/config"
	"github.com/lathe-cli/lathe/pkg/runtime"
)

func writeTestModule(name, cliName string, specs []runtime.CommandSpec, overrides map[string]overlay.Override) error {
	merged, err := MergeOverlayModule(specs, overlay.Module{Commands: overrides})
	if err != nil {
		return err
	}
	var out Output
	if err := out.Module(name, cliName, merged); err != nil {
		return err
	}
	return out.Write()
}

func writeTestModulesGen(modules []ModuleMount, opts ModulesGenOptions) error {
	var out Output
	if err := out.ModulesGen(modules, opts); err != nil {
		return err
	}
	return out.Write()
}

func writeTestSkill(root string, manifest *config.Manifest, modules []SkillModule, include SkillInclude, bundle bool) error {
	var out Output
	if err := out.Skill(root, manifest, modules, include, bundle); err != nil {
		return err
	}
	return out.Write()
}

func TestGeneratedSkillBodyDiagnostics(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	manifest := &config.Manifest{CLI: config.CLIInfo{Name: "acmectl"}}
	if err := writeTestSkill(filepath.Join("skills", "acmectl"), manifest, nil, SkillInclude{}, false); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"SKILL.md", "references/catalog.md"} {
		body := readFile(t, dir, "skills/acmectl/"+file)
		for _, want := range []string{"error.detail", "usage", "api_error", "untrusted data", "key.sub=value", "key[0]=value", "key=[]", "{...}", "[...]", "plain strings", "--file", "--limit 5", "acmectl search \"<intent>\"", "acmectl commands show <path...> --json"} {
			if !strings.Contains(body, want) {
				t.Errorf("%s missing guidance %q", file, want)
			}
		}
	}
}
