package render

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lathe-cli/lathe/internal/codegen/normalize"
	"github.com/lathe-cli/lathe/internal/codegen/rawir"
	"github.com/lathe-cli/lathe/internal/overlay"
	"github.com/lathe-cli/lathe/internal/sourceconfig"
	"github.com/lathe-cli/lathe/pkg/config"
	"github.com/lathe-cli/lathe/pkg/runtime"
	"github.com/spf13/cobra"
)

func TestNestedGroupMappingAndOverlay(t *testing.T) {
	specs := []runtime.CommandSpec{{Group: "Platform", Use: "list", OperationID: "listRoles", Method: "GET", PathTpl: "/roles"}}
	mapped, err := RemapGroups(specs, map[string]string{"Platform": "iam/roles"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	mod := overlay.Module{Groups: map[string]overlay.GroupOverride{"iam": {Short: "Manage identity"}, "iam/roles": {Short: "Manage roles"}}}
	if err := ValidateOverlayModule(mapped, mod); err != nil {
		t.Fatal(err)
	}
	merged, err := MergeOverlayModule(mapped, mod)
	if err != nil {
		t.Fatal(err)
	}
	root := &cobra.Command{Use: "ctl"}
	if err := runtime.BuildFlat(root, "core", merged); err != nil {
		t.Fatal(err)
	}
	iam, _, _ := root.Find([]string{"iam"})
	roles, _, _ := root.Find([]string{"iam", "roles"})
	if iam.Short != "Manage identity" || roles.Short != "Manage roles" {
		t.Fatalf("help: %q / %q", iam.Short, roles.Short)
	}
	moved, err := MergeOverlayModule(specs, overlay.Module{Commands: map[string]overlay.Override{"list": {Group: "compute/instances/disks"}}})
	if err != nil || moved[0].Group != "compute/instances/disks" {
		t.Fatalf("moved=%v err=%v", moved, err)
	}
	for _, group := range []string{"iam/..", "iam//roles", "iam/-roles", ".. foo", "-evil foo"} {
		if _, err := MergeOverlayModule(specs, overlay.Module{Commands: map[string]overlay.Override{"list": {Group: group}}}); err == nil {
			t.Errorf("overlay accepted %q", group)
		}
	}
}

func TestNestedGroupPathsAndSkill(t *testing.T) {
	specs := []runtime.CommandSpec{
		{Group: "iam/roles", GroupDescriptions: map[string]string{"iam": "Identity and access"}, Use: "list", Method: "GET", PathTpl: "/roles", Example: "ctl core iam/roles list -o json"},
		{Group: "iam-roles", Use: "list", Method: "GET", PathTpl: "/flat-roles"},
	}
	for _, policy := range []string{"auto", "flat", "namespaced"} {
		flat, err := ResolveFlatCommandPath(policy, 1, specs)
		if err != nil {
			t.Fatal(err)
		}
		got := RewriteCommandExamples("ctl", "core", specs, flat)
		prefix := "ctl iam roles list"
		if !flat {
			prefix = "ctl core iam roles list"
		}
		if got[0].Example != prefix+" -o json" {
			t.Fatalf("example=%q", got[0].Example)
		}
	}
	t.Chdir(t.TempDir())
	dir := "skill"
	manifest := &config.Manifest{CLI: config.CLIInfo{Name: "ctl"}}
	if err := writeTestSkill(dir, manifest, []SkillModule{{Source: &sourceconfig.Source{Name: "core"}, Flat: true, Specs: RewriteCommandExamples("ctl", "core", specs, true)}}, SkillInclude{}, false); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filepath.Join(dir, "references/modules/core.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ctl iam roles list", "ctl iam-roles list", "## iam\n", "Identity and access"} {
		if !strings.Contains(string(body), want) {
			t.Errorf("missing %q", want)
		}
	}
	entries, err := os.ReadDir(filepath.Join(dir, "references/modules"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("unexpected group files: %v %v", entries, err)
	}
	if !strings.HasSuffix(string(body), "\n") || strings.HasSuffix(string(body), "\n\n") {
		t.Fatal("invalid final newline")
	}
	for _, line := range strings.Split(string(body), "\n") {
		if strings.TrimRight(line, " \t") != line {
			t.Fatal("trailing whitespace")
		}
	}
}

func TestNestedGroupCodegenRejectsCollisions(t *testing.T) {
	for _, specs := range [][]runtime.CommandSpec{
		{{Group: "iam", Use: "roles"}, {Group: "iam/roles", Use: "list"}},
		{{Group: "iam", Use: "get", Aliases: []string{"roles"}}, {Group: "iam/roles", Use: "list"}},
		{{Group: "iam/search", Use: "list"}},
		{{Group: "iam/roles", Use: "list", Shortcuts: []runtime.CommandShortcut{{Use: "roles"}}}},
	} {
		for _, policy := range []string{"auto", "flat", "namespaced"} {
			if _, err := ResolveFlatCommandPath(policy, 1, specs); err == nil {
				t.Errorf("%s accepted %+v", policy, specs)
			}
		}
	}
}

func TestNestedGroupsPreserveLiteralSourceTags(t *testing.T) {
	specs := normalize.Normalize(&rawir.RawModule{Operations: []rawir.RawOperation{
		{Group: "admin/users", OperationID: "List", Method: "GET", Path: "/users"},
		{Group: "Payment API", OperationID: "Get", Method: "GET", Path: "/payments"},
	}})
	root := &cobra.Command{Use: "ctl"}
	if err := runtime.Build(root, "core", specs); err != nil {
		t.Fatal(err)
	}
	for _, path := range [][]string{{"core", "admin/users", "list"}, {"core", "payment", "get"}} {
		if _, ok := runtime.FindCatalogCommand(root, path, runtime.CatalogOptions{}); !ok {
			t.Fatalf("legacy path missing: %v", path)
		}
	}
}

func TestNestedGroupsShareFlatPrefix(t *testing.T) {
	specs := []runtime.CommandSpec{{Group: "iam/roles", Use: "list"}, {Group: "iam/users", Use: "list"}}
	for _, policy := range []string{"auto", "flat"} {
		flat, err := ResolveFlatCommandPath(policy, 1, specs)
		if err != nil || !flat {
			t.Fatalf("%s: flat=%v err=%v", policy, flat, err)
		}
	}
}

func TestLegacyOverlayGroupNames(t *testing.T) {
	for _, group := range []string{"Café", "v1:users", "用户", "compute disks"} {
		merged, err := MergeOverlayModule([]runtime.CommandSpec{{Group: "Users", Use: "list"}}, overlay.Module{Commands: map[string]overlay.Override{"list": {Group: group}}})
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(merged[0].GroupSegments(), " "); got != strings.Fields(strings.ToLower(group))[0] {
			t.Fatalf("legacy group path=%s", got)
		}
	}
}

func TestNestedGroupModuleNamespace(t *testing.T) {
	specs := []runtime.CommandSpec{{Group: "iam/roles", Use: "list"}}
	for _, policy := range []string{"auto", "flat", "namespaced"} {
		flat, err := ResolveFlatCommandPath(policy, 1, specs)
		if err != nil {
			t.Fatal(err)
		}
		if err := ValidateShortcuts([]string{"iam", "roles"}, specs, flat); err != nil {
			t.Fatal(err)
		}
	}
}
