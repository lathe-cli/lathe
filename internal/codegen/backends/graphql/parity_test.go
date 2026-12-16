package graphql

import (
	"context"
	"strings"
	"testing"

	"github.com/lathe-cli/lathe/internal/codegen/normalize"
	"github.com/lathe-cli/lathe/internal/sourceconfig"
	"github.com/lathe-cli/lathe/internal/testutil"
	"github.com/lathe-cli/lathe/pkg/runtime"
)

func TestParse_CyclicInputDefsCollisionsEnumListsAndSetOnlyFields(t *testing.T) {
	const sdl = `
enum Status { READY PENDING }
input OwnerFilter { name: String }
input RuleInput { field: String!, value: String! }
input AppFilter {
  ownerName: String
  owner: OwnerFilter
  statuses: [Status!]
  rules: [RuleInput!]
  and: [AppFilter!]
  not: AppFilter
}
type Query {
  apps(filter: AppFilter): [App!]!
}
type App { id: ID!, name: String!, status: Status! }
`
	mod, err := parseSDL(t, sdl, []string{"apps"}, nil)
	testutil.Require(t, err == nil, "parseSDL: %v", err)
	testutil.Require(t, mod.Schemas["AppFilter"] != nil && mod.Schemas["RuleInput"] != nil, "schemas = %v", mod.Schemas)

	op := byID(mod.Operations)["console_apps"]
	paramByName := map[string]string{}
	var statusItemEnum []string
	for _, p := range op.Parameters {
		paramByName[p.Name] = p.Type
		if p.Name == "filter.statuses" {
			statusItemEnum = p.ItemEnum
		}
	}
	testutil.Check(t, paramByName["filter.ownerName"] == "string", "expected shallower filter.ownerName flag")
	testutil.Check(t, paramByName["filter.owner.name"] == "", "colliding deeper filter.owner.name should fall back to set_only_fields")
	testutil.Check(t, len(statusItemEnum) == 2 && statusItemEnum[0] == "READY", "ItemEnum = %v", statusItemEnum)

	setOnly := map[string]bool{}
	for _, f := range op.RequestBody.SetOnlyFields {
		setOnly[f] = true
	}
	for _, want := range []string{"filter.owner.name", "filter.rules", "filter.and", "filter.not"} {
		testutil.Check(t, setOnly[want], "missing %q in SetOnlyFields %v", want, op.RequestBody.SetOnlyFields)
	}

	specs := normalize.Normalize(mod)
	testutil.Require(t, len(specs) == 1 && len(specs[0].RequestBody.Defs) >= 3, "defs = %v", specs[0].RequestBody.Defs)
	testutil.Check(t, specs[0].Output.ListPath == "data.apps" && specs[0].Output.ErrorPath == "errors", "output = %+v", specs[0].Output)
	testutil.Check(t, len(specs[0].Output.DefaultColumns) >= 3, "default columns = %v", specs[0].Output.DefaultColumns)
}

func TestParse_RelayDepthExemptionSingleObjectResultPathAndGuaranteedColumns(t *testing.T) {
	const sdl = `
type Query {
  listApps(first: Int, after: String): AppConnection!
  getApp(id: ID!): App
}
type AppConnection {
  nodes: [App!]!
  pageInfo: PageInfo!
}
type PageInfo { endCursor: String, hasNextPage: Boolean! }
type App { id: ID!, name: String!, owner: Owner }
type Owner { id: ID!, email: String! }
`
	maxDepth := 1
	cfg := &sourceconfig.GraphQLConfig{
		Schema: "schema.graphql",
		Expose: &sourceconfig.GraphQLExpose{Queries: []string{"listApps", "getApp"}},
		Selection: &sourceconfig.GraphQLSelectionPolicy{
			MaxDepth: &maxDepth,
		},
		Output: []sourceconfig.GraphQLOutputPolicy{
			{Match: []string{"listApps"}, ListPath: "data.listApps.nodes", DefaultColumns: []string{"id", "name", "owner.email"}},
		},
	}
	mod, err := parseSDLWithConfig(t, sdl, cfg)
	testutil.Require(t, err == nil, "parseSDLWithConfig: %v", err)
	ops := byID(mod.Operations)

	listQ := queryDocument(t, ops["console_listApps"])
	for _, want := range []string{"nodes", "pageInfo", "endCursor", "owner", "email"} {
		testutil.Check(t, strings.Contains(listQ, want), "listApps query missing %q:\n%s", want, listQ)
	}
	testutil.Check(t, ops["console_listApps"].Output.Pagination != nil && ops["console_listApps"].Output.ErrorPath == "errors", "listApps output = %+v", ops["console_listApps"].Output)

	getApp := ops["console_getApp"]
	testutil.Check(t, getApp.Output != nil && getApp.Output.ResultPath == "data.getApp" && getApp.Output.ErrorPath == "errors", "getApp output = %+v", getApp.Output)

	prunedCfg := &sourceconfig.GraphQLConfig{
		Schema: "schema.graphql",
		Expose: &sourceconfig.GraphQLExpose{Queries: []string{"listApps"}},
		Selection: &sourceconfig.GraphQLSelectionPolicy{
			Prune: []string{"Owner.email"},
		},
		Output: []sourceconfig.GraphQLOutputPolicy{
			{Match: []string{"listApps"}, ListPath: "data.listApps.nodes", DefaultColumns: []string{"id", "owner.email"}},
		},
	}
	_, err = parseSDLWithConfig(t, sdl, prunedCfg)
	testutil.Require(t, err != nil && strings.Contains(err.Error(), "pruned"), "expected error for pruned default column, got %v", err)

	badListCfg := &sourceconfig.GraphQLConfig{
		Schema: "schema.graphql",
		Expose: &sourceconfig.GraphQLExpose{Queries: []string{"listApps"}},
		Output: []sourceconfig.GraphQLOutputPolicy{
			{Match: []string{"listApps"}, ListPath: "data.listApps.nonexistent", DefaultColumns: []string{"id"}},
		},
	}
	_, err = parseSDLWithConfig(t, sdl, badListCfg)
	testutil.Require(t, err != nil && strings.Contains(err.Error(), "nonexistent"), "expected error for invalid list_path, got %v", err)

	autoListColsCfg := &sourceconfig.GraphQLConfig{
		Schema: "schema.graphql",
		Expose: &sourceconfig.GraphQLExpose{Queries: []string{"listApps"}},
		Selection: &sourceconfig.GraphQLSelectionPolicy{
			MaxDepth: &maxDepth,
		},
		Output: []sourceconfig.GraphQLOutputPolicy{
			{Match: []string{"listApps"}, DefaultColumns: []string{"id", "owner.email"}},
		},
	}
	autoMod, err := parseSDLWithConfig(t, sdl, autoListColsCfg)
	testutil.Require(t, err == nil, "auto list_path + explicit default_columns failed: %v", err)
	autoQ := queryDocument(t, byID(autoMod.Operations)["console_listApps"])
	testutil.Check(t, strings.Contains(autoQ, "owner") && strings.Contains(autoQ, "email"), "auto list_path query missing owner.email:\n%s", autoQ)

	const cyclicSDL = `
type Query { vm(id: ID!): Vm }
type Vm { id: ID!, name: String!, cluster: Cluster }
type Cluster { id: ID!, vms: [Vm!]! }
`
	cyclicCfg := &sourceconfig.GraphQLConfig{
		Schema: "schema.graphql",
		Expose: &sourceconfig.GraphQLExpose{Queries: []string{"vm"}},
		Output: []sourceconfig.GraphQLOutputPolicy{
			{Match: []string{"vm"}, DefaultColumns: []string{"id", "cluster.vms.id"}},
		},
	}
	cyclicMod, err := parseSDLWithConfig(t, cyclicSDL, cyclicCfg)
	testutil.Require(t, err == nil, "cyclic default_columns failed: %v", err)
	cyclicQ := queryDocument(t, byID(cyclicMod.Operations)["console_vm"])
	testutil.Check(t, strings.Contains(cyclicQ, "cluster") && strings.Contains(cyclicQ, "vms { id }"), "cyclic query missing cluster.vms.id:\n%s", cyclicQ)

	const digitCollisionSDL = `
input FilterInput { v2ID: String, v2id: String }
type Query { search(filter: FilterInput): [String!]! }
`
	colMod, err := parseSDL(t, digitCollisionSDL, []string{"search"}, nil)
	testutil.Require(t, err == nil, "digit collision parse failed: %v", err)
	colSpecs := normalize.Normalize(colMod)
	testutil.Require(t, len(colSpecs) == 1, "specs = %d", len(colSpecs))
	testutil.NoError(t, runtime.ValidateParamFlags(colSpecs[0].Params))

	const closedSDL = `
scalar JSON
input AppFilter { name: String }
type Query { apps(first: Int, filter: AppFilter, custom: JSON): [String!]! }
`
	closedMod, err := parseSDL(t, closedSDL, []string{"apps"}, nil)
	testutil.NoError(t, err)
	closedSpec := normalize.Normalize(closedMod)[0]
	_, err = runtime.InvokeOperation(context.Background(), closedSpec, runtime.OperationInput{
		HasFile:  true,
		FileBody: []byte(`{"firts":5}`),
	}, runtime.OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
	testutil.Require(t, err != nil && strings.Contains(err.Error(), "#/variables/firts"), "GraphQL unknown root variable in --file accepted: %v", err)
	_, err = runtime.InvokeOperation(context.Background(), closedSpec, runtime.OperationInput{
		HasFile:  true,
		FileBody: []byte(`{"filter":{"nmae":"demo"}}`),
	}, runtime.OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
	testutil.Require(t, err != nil && strings.Contains(err.Error(), "#/variables/filter/nmae"), "GraphQL unknown InputObject field in --file accepted: %v", err)
	_, err = runtime.InvokeOperation(context.Background(), closedSpec, runtime.OperationInput{
		HasFile:  true,
		FileBody: []byte(`{"custom":{"any":"nested"}}`),
	}, runtime.OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
	testutil.NoError(t, err)
}
