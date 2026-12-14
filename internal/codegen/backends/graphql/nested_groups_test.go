package graphql

import (
	"github.com/lathe-cli/lathe/internal/codegen/normalize"
	"github.com/lathe-cli/lathe/internal/sourceconfig"
	"github.com/lathe-cli/lathe/pkg/runtime"
	"github.com/spf13/cobra"
	"strings"
	"testing"
)

func TestNestedGroupPolicyMount(t *testing.T) {
	cfg := &sourceconfig.GraphQLConfig{Schema: "schema.graphql", Expose: &sourceconfig.GraphQLExpose{Queries: []string{"apps"}}, Groups: []sourceconfig.GraphQLGroupPolicy{{Match: []string{"apps"}, Group: "compute/instances/apps"}}}
	mod, err := parseSDLWithConfig(t, consoleSDL, cfg)
	if err != nil {
		t.Fatal(err)
	}
	specs := normalize.Normalize(mod)
	root := &cobra.Command{Use: "ctl"}
	if err := runtime.Build(root, "core", specs); err != nil {
		t.Fatal(err)
	}
	entry, ok := runtime.FindCatalogCommand(root, []string{"core", "compute", "instances", "apps", "apps"}, runtime.CatalogOptions{})
	if !ok || strings.Join(entry.Path, " ") != "core compute instances apps apps" {
		t.Fatalf("nested GraphQL operation missing: %+v", entry)
	}
}
