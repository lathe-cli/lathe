package runtime

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestNestedGroupMount(t *testing.T) {
	for _, flat := range []bool{true, false} {
		root := newRootWithModuleGroup()
		root.PersistentFlags().String("tenant", "", "Tenant")
		specs := []CommandSpec{
			{Group: "iam/roles", Use: "list", Method: "GET", PathTpl: "/roles"},
			{Group: "iam/roles/permissions", Use: "get", Hidden: true, Method: "GET", PathTpl: "/permissions"},
			{Group: "compute/instances/disks", Use: "list", Hidden: true, Method: "GET", PathTpl: "/disks"},
		}
		mount := Build
		path := []string{"demo", "iam", "roles", "list"}
		if flat {
			mount = BuildFlat
			path = path[1:]
		}
		if err := mount(root, "demo", specs); err != nil {
			t.Fatal(err)
		}
		entry, ok := FindCatalogCommand(root, path, CatalogOptions{})
		if !ok || entry.Group != "iam/roles" || strings.Join(entry.Path, " ") != strings.Join(path, " ") {
			t.Fatalf("nested leaf missing: %+v", entry)
		}
		leaf, rest, err := root.Find(path)
		if err != nil || len(rest) != 0 || leaf.Name() != "list" || leaf.InheritedFlags().Lookup("tenant") == nil {
			t.Fatalf("leaf or flags missing: %v %v", rest, err)
		}
		roles := leaf.Parent()
		if roles.Hidden || roles.Parent().Hidden || !findChildCommand(roles, "permissions").Hidden {
			t.Fatal("visibility does not follow descendants")
		}
		if _, ok := FindCatalogCommand(root, path[:len(path)-1], CatalogOptions{}); ok {
			t.Fatal("group is cataloged as a leaf")
		}
	}
}

func TestNestedGroupRejectsCollisions(t *testing.T) {
	cases := [][]CommandSpec{
		{{Group: "iam/roles/test", GroupPath: []string{"iam/roles", "test"}, Use: "list"}},
		{{Group: "iam", Use: "roles"}, {Group: "iam/roles", Use: "list"}},
		{{Group: "iam", Use: "get", Aliases: []string{"roles"}}, {Group: "iam/roles", Use: "list"}},
		{{Group: "iam/roles", Use: "list"}, {Group: "IAM/users", Use: "get"}},
		{{Group: "iam/auth", Use: "list"}},
		{{Group: "iam/roles", Use: "list", Shortcuts: []CommandShortcut{{Use: "roles"}}}},
	}
	for i, specs := range cases {
		for _, mount := range []func(*cobra.Command, string, []CommandSpec) error{Build, BuildFlat} {
			root := newRootWithModuleGroup()
			if err := mount(root, "demo", specs); err == nil {
				t.Errorf("case %d accepted", i)
			}
			if len(root.Commands()) != 0 {
				t.Errorf("case %d partially mounted", i)
			}
		}
	}
}

func TestNestedGroupRejectsUnsafePaths(t *testing.T) {
	for _, group := range []string{".", "..", "-users", "/users", "users/", "users//roles", "users/.", "users/..", "users/-roles", "users/a b", "users/💥", "users/roles?"} {
		root := newRootWithModuleGroup()
		if err := BuildFlat(root, "demo", []CommandSpec{{Group: group, Use: "list"}}); err == nil {
			t.Errorf("accepted %q", group)
		}
	}
}

func TestNestedGroupRootCollisionMountOrder(t *testing.T) {
	for _, workflowFirst := range []bool{false, true} {
		root := newRootWithModuleGroup()
		specs := []CommandSpec{{Group: "iam/roles", Use: "list", Method: "GET", PathTpl: "/roles"}}
		workflows := []WorkflowSpec{{Use: "roles"}}
		if workflowFirst {
			if err := BuildWorkflows(root, workflows); err != nil {
				t.Fatal(err)
			}
			if err := Build(root, "demo", specs); err == nil {
				t.Fatal("nested group shadows workflow")
			}
		} else {
			if err := Build(root, "demo", specs); err != nil {
				t.Fatal(err)
			}
			if err := BuildWorkflows(root, workflows); err == nil {
				t.Fatal("workflow shadows nested group")
			}
			other := []CommandSpec{{Group: "other", Use: "list", Shortcuts: []CommandShortcut{{Use: "roles"}}}}
			if err := Build(root, "extra", other); err == nil {
				t.Fatal("shortcut shadows nested group")
			}
		}
	}
}

func TestNestedGroupDescriptionOrder(t *testing.T) {
	specs := []CommandSpec{
		{Group: "iam/roles", Use: "list", GroupDescriptions: map[string]string{"iam": "Manage identity"}},
		{Group: "iam", Use: "get", GroupShort: "Manage identity"},
	}
	for _, reverse := range []bool{false, true} {
		if reverse {
			specs[0], specs[1] = specs[1], specs[0]
		}
		root := newRootWithModuleGroup()
		if err := BuildFlat(root, "core", specs); err != nil {
			t.Fatal(err)
		}
		if mustFindChild(t, root, "iam").Short != "Manage identity" {
			t.Fatal("ancestor description missing")
		}
	}
	specs[0].GroupShort = "Conflict"
	if err := BuildFlat(newRootWithModuleGroup(), "core", specs); err == nil {
		t.Fatal("conflicting explicit descriptions accepted")
	}
}

func TestNestedGroupsAcrossModules(t *testing.T) {
	for _, group := range []string{"iam/roles", "compute/roles"} {
		root := newRootWithModuleGroup()
		if err := Build(root, "core", []CommandSpec{{Group: "iam/roles", Use: "list", Method: "GET", PathTpl: "/roles"}}); err != nil {
			t.Fatal(err)
		}
		if err := Build(root, "ext", []CommandSpec{{Group: group, Use: "list", Method: "GET", PathTpl: "/other-roles"}}); err != nil {
			t.Fatal(err)
		}
		path := append([]string{"ext"}, CommandSpec{Group: group}.GroupSegments()...)
		path = append(path, "list")
		if _, ok := FindCatalogCommand(root, path, CatalogOptions{}); !ok {
			t.Fatalf("missing independent module path: %v", path)
		}
	}
	for _, moduleFirst := range []bool{false, true} {
		root := newRootWithModuleGroup()
		nested := []CommandSpec{{Group: "iam/roles", Use: "list"}}
		if moduleFirst {
			if err := Build(root, "roles", nil); err != nil {
				t.Fatal(err)
			}
			if err := Build(root, "core", nested); err != nil {
				t.Fatal(err)
			}
		} else {
			if err := Build(root, "core", nested); err != nil {
				t.Fatal(err)
			}
			if err := Build(root, "roles", nil); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestLegacySingleGroupNames(t *testing.T) {
	for _, group := range []string{"Café", "v1:users", "用户", "compute disks"} {
		root := newRootWithModuleGroup()
		if err := BuildFlat(root, "core", []CommandSpec{{Group: group, Use: "list", Method: "GET", PathTpl: "/users"}}); err != nil {
			t.Fatal(err)
		}
		if _, ok := FindCatalogCommand(root, []string{strings.Fields(strings.ToLower(group))[0], "list"}, CatalogOptions{}); !ok {
			t.Fatalf("legacy path missing: %s", group)
		}
	}
}

func TestNestedGroupModuleNamespace(t *testing.T) {
	for _, flat := range []bool{false, true} {
		root := newRootWithModuleGroup()
		mount := Build
		path := []string{"iam", "iam", "roles", "list"}
		if flat {
			mount = BuildFlat
			path = path[1:]
		}
		if err := mount(root, "iam", []CommandSpec{{Group: "iam/roles", Use: "list", Method: "GET", PathTpl: "/roles"}}); err != nil {
			t.Fatal(err)
		}
		if _, ok := FindCatalogCommand(root, path, CatalogOptions{}); !ok {
			t.Fatalf("missing leaf: %v", path)
		}
	}
	for _, reverse := range []bool{false, true} {
		root := newRootWithModuleGroup()
		modules := []string{"Roles API", "core"}
		if reverse {
			modules[0], modules[1] = modules[1], modules[0]
		}
		for _, module := range modules {
			if err := Build(root, module, []CommandSpec{{Group: "iam/roles", Use: "list"}}); err != nil {
				t.Fatal(err)
			}
			if _, ok := FindCatalogCommand(root, []string{strings.Fields(module)[0], "iam", "roles", "list"}, CatalogOptions{}); !ok {
				t.Fatal("module namespace lost")
			}
		}
	}
}

func TestNestedGroupRootSiblingCollision(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		root := newRootWithModuleGroup()
		specs := []CommandSpec{{Group: "iam/roles", Use: "list"}}
		if reverse {
			if err := Build(root, "iam API", nil); err != nil {
				t.Fatal(err)
			}
			if err := BuildFlat(root, "core", specs); err == nil {
				t.Fatal("flat group shadows module root")
			}
		} else {
			if err := BuildFlat(root, "core", specs); err != nil {
				t.Fatal(err)
			}
			if err := Build(root, "iam API", nil); err == nil {
				t.Fatal("module root shadows flat group")
			}
		}
	}
}
