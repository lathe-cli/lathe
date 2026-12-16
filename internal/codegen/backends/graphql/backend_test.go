package graphql

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/vektah/gqlparser/v2"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/validator"
	"github.com/vektah/gqlparser/v2/validator/rules"

	"github.com/lathe-cli/lathe/internal/codegen/normalize"
	"github.com/lathe-cli/lathe/internal/codegen/rawir"
	"github.com/lathe-cli/lathe/internal/sourceconfig"
	"github.com/lathe-cli/lathe/pkg/runtime"

	"github.com/lathe-cli/lathe/internal/testutil"
)

const consoleSDL = `
type Query {
  apps(first: Int): [App!]!
  app(id: ID!): App
  secret: String
}

type Mutation {
  createApp(name: String!): App!
  deleteApp(id: ID!): Boolean!
}

type App {
  id: ID!
  name: String!
  owner: User
}

type User {
  id: ID!
  email: String!
}
`

func parseSDL(t *testing.T, sdl string, queries, mutations []string) (*rawir.RawModule, error) {
	t.Helper()
	return parseSDLWithConfig(t, sdl, &sourceconfig.GraphQLConfig{
		Schema: "schema.graphql",
		Expose: &sourceconfig.GraphQLExpose{Queries: queries, Mutations: mutations},
	})
}

func parseSDLWithConfig(t *testing.T, sdl string, cfg *sourceconfig.GraphQLConfig) (*rawir.RawModule, error) {
	t.Helper()
	dir := t.TempDir()
	testutil.NoError(t, os.WriteFile(filepath.Join(dir, "schema.graphql"), []byte(sdl), 0o644))
	src := &sourceconfig.Source{
		Name:    "console",
		Backend: sourceconfig.BackendGraphQL,
		GraphQL: cfg,
	}
	return Parse(src, dir)
}

func byID(ops []rawir.RawOperation) map[string]rawir.RawOperation {
	m := make(map[string]rawir.RawOperation, len(ops))
	for _, op := range ops {
		m[op.OperationID] = op
	}
	return m
}

func queryDocument(t *testing.T, op rawir.RawOperation) string {
	t.Helper()
	var env map[string]any
	testutil.NoError(t, json.Unmarshal([]byte(op.RequestBody.Template), &env))
	q, _ := env["query"].(string)
	return q
}

func TestParse_ExposesOnlyPolicyMatchedOps(t *testing.T) {
	mod, err := parseSDL(t, consoleSDL, []string{"app*"}, []string{"createApp"})
	testutil.Require(t, err == nil, "%v", err)
	ops := byID(mod.Operations)
	testutil.Require(t, len(mod.Operations) == 3, "ops = %d, want 3 (got %v)", len(mod.Operations), ops)
	for _, want := range []string{"console_apps", "console_app", "console_createApp"} {
		if _, ok := ops[want]; !ok {
			t.Errorf("missing exposed op %q", want)
		}
	}
	for _, no := range []string{"console_secret", "console_deleteApp"} {
		if _, ok := ops[no]; ok {
			t.Errorf("op %q must not be exposed", no)
		}
	}
}

func TestParse_BakesEnvelopeAndVariables(t *testing.T) {
	mod, err := parseSDL(t, consoleSDL, []string{"apps"}, []string{"createApp"})
	testutil.Require(t, err == nil, "%v", err)
	ops := byID(mod.Operations)

	create := ops["console_createApp"]
	testutil.Require(t, create.Method == "POST" && create.Path == "/graphql", "http = %s %s, want POST /graphql", create.Method, create.Path)
	testutil.Require(t, create.RequestBody != nil && create.RequestBody.MergePath == "variables", "envelope = %+v", create.RequestBody)

	var env map[string]any
	testutil.NoError(t, json.Unmarshal([]byte(create.RequestBody.Template), &env))
	q, _ := env["query"].(string)
	for _, want := range []string{
		"mutation createApp($name: String!)",
		"createApp(name: $name)",
		"id", "name", "owner", "email",
	} {
		testutil.Check(t, strings.Contains(q, want), "baked query missing %q:\n%s", want, q)
	}
	if _, ok := env["variables"].(map[string]any); !ok {
		t.Errorf("variables envelope missing/!object: %#v", env["variables"])
	}

	testutil.Require(t, len(create.Parameters) == 1, "createApp params = %+v, want 1", create.Parameters)
	p := create.Parameters[0]
	testutil.Require(t, p.Name == "name" && p.In == "variable" && p.Required && p.Type == "string", "name variable = %+v", p)

	apps := ops["console_apps"]
	testutil.Require(t, len(apps.Parameters) == 1, "apps params = %+v, want 1", apps.Parameters)
	if ap := apps.Parameters[0]; ap.Name != "first" || ap.Required || ap.Type != "integer" {
		t.Fatalf("first variable = %+v", ap)
	}
}

func TestParse_GeneratesValidGraphQLDocuments(t *testing.T) {
	mod, err := parseSDL(t, consoleSDL, []string{"*"}, []string{"createApp"})
	testutil.Require(t, err == nil, "%v", err)
	schema, err := gqlparser.LoadSchema(&ast.Source{Name: "schema.graphql", Input: consoleSDL})
	testutil.Require(t, err == nil, "reload schema: %v", err)
	for _, op := range mod.Operations {
		var env map[string]any
		testutil.NoError(t, json.Unmarshal([]byte(op.RequestBody.Template), &env))
		q, _ := env["query"].(string)
		if _, errs := gqlparser.LoadQueryWithRules(schema, q, rules.NewDefaultRules()); len(errs) != 0 {
			t.Errorf("%s: generated invalid document: %v\n%s", op.OperationID, errs, q)
		}
	}
}

func TestParse_NormalizesToDistinctCommands(t *testing.T) {
	mod, err := parseSDL(t, consoleSDL, []string{"apps"}, []string{"createApp"})
	testutil.Require(t, err == nil, "%v", err)
	specs := normalize.Normalize(mod)
	testutil.Require(t, len(specs) == 2, "specs = %d, want 2", len(specs))
	byUse := make(map[string]runtime.CommandSpec, len(specs))
	for _, s := range specs {
		byUse[s.Use] = s
	}
	for _, use := range []string{"apps", "create-app"} {
		s, ok := byUse[use]
		testutil.Require(t, ok, "missing command %q (got %v)", use, byUse)
		testutil.Check(t, s.Method == "POST" && s.PathTpl == "/graphql", "%s: http = %s %s, want POST /graphql", use, s.Method, s.PathTpl)
		testutil.Check(t, s.RequestBody != nil && s.RequestBody.MergePath == "variables" && s.RequestBody.Template != "", "%s: envelope = %+v", use, s.RequestBody)
	}
	create := byUse["create-app"]
	testutil.Require(t, len(create.Params) == 1, "create-app params = %+v, want 1", create.Params)
	if p := create.Params[0]; p.In != runtime.InVariable || p.Flag != "name" || !p.Required || p.GoType != "string" {
		t.Fatalf("create-app variable flag = %+v", p)
	}
}

func TestParse_AppliesGraphQLGroupAndOutputPolicy(t *testing.T) {
	const sdl = `
type Query { apps(first: Int): AppConnection! }
type AppConnection { nodes: [App!]! }
type App { id: ID!, name: String! }
`
	cfg := &sourceconfig.GraphQLConfig{
		Schema: "schema.graphql",
		Expose: &sourceconfig.GraphQLExpose{
			Queries: []string{"apps"},
		},
		Groups: []sourceconfig.GraphQLGroupPolicy{
			{Match: []string{"app*"}, Group: "Applications"},
		},
		Output: []sourceconfig.GraphQLOutputPolicy{
			{Match: []string{"apps"}, ListPath: "data.apps.nodes", DefaultColumns: []string{"id", "name"}},
		},
	}
	mod, err := parseSDLWithConfig(t, sdl, cfg)
	testutil.Require(t, err == nil, "%v", err)
	apps := byID(mod.Operations)["console_apps"]
	testutil.Require(t, apps.Group == "Applications", "raw group = %q, want Applications", apps.Group)
	testutil.Require(t, apps.Output != nil && apps.Output.ListPath == "data.apps.nodes" && strings.Join(apps.Output.DefaultColumns, ",") == "id,name", "raw output = %+v", apps.Output)
	specs := normalize.Normalize(mod)
	testutil.Require(t, len(specs) == 1, "specs = %d, want 1", len(specs))
	testutil.Require(t, specs[0].Group == "Applications", "normalized group = %q, want Applications", specs[0].Group)
	testutil.Require(t, specs[0].Output.ListPath == "data.apps.nodes" && strings.Join(specs[0].Output.DefaultColumns, ",") == "id,name", "normalized output = %+v", specs[0].Output)
}

func TestParse_DerivesRelayBodyCursorPagination(t *testing.T) {
	const sdl = `
type Query { listApps(first: Int, after: String): AppConnection! }
type AppConnection { nodes: [App!]!, pageInfo: PageInfo! }
type PageInfo { endCursor: String, hasNextPage: Boolean! }
type App { id: ID!, name: String! }
`
	cfg := &sourceconfig.GraphQLConfig{
		Schema: "schema.graphql",
		Expose: &sourceconfig.GraphQLExpose{
			Queries: []string{"listApps"},
		},
		Output: []sourceconfig.GraphQLOutputPolicy{
			{Match: []string{"listApps"}, ListPath: "data.listApps.nodes", DefaultColumns: []string{"id", "name"}},
		},
	}
	mod, err := parseSDLWithConfig(t, sdl, cfg)
	testutil.Require(t, err == nil, "%v", err)
	op := byID(mod.Operations)["console_listApps"]
	testutil.Require(t, op.Output != nil && op.Output.Pagination != nil, "raw output pagination = %+v", op.Output)
	if got := *op.Output.Pagination; got.Strategy != "body-cursor" || got.TokenParam != "variables.after" || got.TokenField != "data.listApps.pageInfo.endCursor" || got.LimitParam != "variables.first" {
		t.Fatalf("raw pagination = %+v", got)
	}
	specs := normalize.Normalize(mod)
	testutil.Require(t, len(specs) == 1 && specs[0].Output.Pagination != nil, "normalized pagination missing: %+v", specs)
	if got := *specs[0].Output.Pagination; got.Strategy != "body-cursor" || got.TokenParam != "variables.after" || got.TokenField != "data.listApps.pageInfo.endCursor" || got.LimitParam != "variables.first" {
		t.Fatalf("normalized pagination = %+v", got)
	}
}

func TestParse_AppliesGraphQLSelectionPolicy(t *testing.T) {
	maxDepth := 1
	cfg := &sourceconfig.GraphQLConfig{
		Schema: "schema.graphql",
		Expose: &sourceconfig.GraphQLExpose{
			Queries: []string{"apps"},
		},
		Selection: &sourceconfig.GraphQLSelectionPolicy{
			MaxDepth: &maxDepth,
			Prune:    []string{"App.name"},
		},
	}
	mod, err := parseSDLWithConfig(t, consoleSDL, cfg)
	testutil.Require(t, err == nil, "%v", err)
	q := queryDocument(t, byID(mod.Operations)["console_apps"])
	testutil.Require(t, strings.Contains(q, "id"), "query should keep unpruned scalar field:\n%s", q)
	for _, no := range []string{"name", "owner", "email"} {
		testutil.Require(t, !strings.Contains(q, no), "query should not include %q under selection policy:\n%s", no, q)
	}
}

func TestParse_FailsClosedOnAmbiguousGraphQLGroupPolicy(t *testing.T) {
	cfg := &sourceconfig.GraphQLConfig{
		Schema: "schema.graphql",
		Expose: &sourceconfig.GraphQLExpose{
			Queries: []string{"apps"},
		},
		Groups: []sourceconfig.GraphQLGroupPolicy{
			{Match: []string{"app*"}, Group: "Applications"},
			{Match: []string{"apps"}, Group: "Apps"},
		},
	}
	_, err := parseSDLWithConfig(t, consoleSDL, cfg)
	testutil.Require(t, err != nil, "expected fail-closed error for ambiguous group policy")
	testutil.Check(t, strings.Contains(err.Error(), "multiple graphql.groups"), "error = %v, want to mention multiple graphql.groups rules", err)
}

func TestParse_FailsClosedOnAmbiguousGraphQLOutputPolicy(t *testing.T) {
	cfg := &sourceconfig.GraphQLConfig{
		Schema: "schema.graphql",
		Expose: &sourceconfig.GraphQLExpose{
			Queries: []string{"apps"},
		},
		Output: []sourceconfig.GraphQLOutputPolicy{
			{Match: []string{"app*"}, ListPath: "data.apps.nodes"},
			{Match: []string{"apps"}, DefaultColumns: []string{"id"}},
		},
	}
	_, err := parseSDLWithConfig(t, consoleSDL, cfg)
	testutil.Require(t, err != nil, "expected fail-closed error for ambiguous output policy")
	testutil.Check(t, strings.Contains(err.Error(), "multiple graphql.output"), "error = %v, want to mention multiple graphql.output rules", err)
}

func TestParse_FailsClosedWhenNoSelectableFields(t *testing.T) {
	const sdl = `
type Query { thing: Thing }
type Thing { needsArg(x: ID!): String }
`
	_, err := parseSDL(t, sdl, []string{"thing"}, nil)
	testutil.Require(t, err != nil, "expected fail-closed error: Thing has no auto-selectable fields")
	testutil.Check(t, strings.Contains(err.Error(), "no selectable fields"), "error = %v, want to mention no selectable fields", err)
}

func TestParse_FailsClosedWhenSelectionPolicyPrunesAllFields(t *testing.T) {
	const sdl = `
type Query { app: App }
type App { id: ID! }
`
	cfg := &sourceconfig.GraphQLConfig{
		Schema: "schema.graphql",
		Expose: &sourceconfig.GraphQLExpose{
			Queries: []string{"app"},
		},
		Selection: &sourceconfig.GraphQLSelectionPolicy{Prune: []string{"App.id"}},
	}
	_, err := parseSDLWithConfig(t, sdl, cfg)
	testutil.Require(t, err != nil, "expected fail-closed error after selection policy prunes every field")
	testutil.Check(t, strings.Contains(err.Error(), "no selectable fields"), "error = %v, want to mention no selectable fields", err)
}

func TestParse_FloatArgBecomesNumberVariable(t *testing.T) {
	const sdl = `
type Query { ping: String }
type Mutation { setWeight(weight: Float!): App! }
type App { id: ID! }
`
	mod, err := parseSDL(t, sdl, nil, []string{"setWeight"})
	testutil.Require(t, err == nil, "%v", err)
	specs := normalize.Normalize(mod)
	testutil.Require(t, len(specs) == 1, "specs = %d, want 1", len(specs))
	p := specs[0].Params
	testutil.Require(t, len(p) == 1 && p[0].Name == "weight" && p[0].GoType == "float64" && p[0].Required, "weight variable = %+v", p)
}

func TestParse_ScalarListArgsPreserveElementType(t *testing.T) {
	const sdl = `
type Query { ping: String }
type Mutation {
  setAll(ids: [Int!]!, weights: [Float!]!, flags: [Boolean!]!, tags: [String!]!): App!
}
type App { id: ID! }
`
	mod, err := parseSDL(t, sdl, nil, []string{"setAll"})
	testutil.Require(t, err == nil, "%v", err)
	specs := normalize.Normalize(mod)
	testutil.Require(t, len(specs) == 1, "specs = %d, want 1", len(specs))
	got := map[string]string{}
	for _, p := range specs[0].Params {
		got[p.Name] = p.GoType
	}
	want := map[string]string{"ids": "[]int64", "weights": "[]float64", "flags": "[]bool", "tags": "[]string"}
	testutil.Require(t, len(got) == len(want), "params = %#v, want %#v", got, want)
	for name, wantType := range want {
		testutil.Check(t, got[name] == wantType, "%s GoType = %q, want %q", name, got[name], wantType)
	}
}

func TestParse_ExpandsRequiredInputObjectLeafArgs(t *testing.T) {
	const sdl = `
input CreateAppInput { name: String!, region: String }
type Query { ping: String }
type Mutation { createApp(input: CreateAppInput!): App! }
type App { id: ID! }
`
	mod, err := parseSDL(t, sdl, nil, []string{"createApp"})
	testutil.Require(t, err == nil, "%v", err)
	create := byID(mod.Operations)["console_createApp"]
	got := map[string]rawir.RawParameter{}
	for _, p := range create.Parameters {
		got[p.Name] = p
	}
	if p := got["input.name"]; p.In != "variable" || !p.Required || p.Type != "string" {
		t.Fatalf("input.name variable = %+v", p)
	}
	if p := got["input.region"]; p.In != "variable" || p.Required || p.Type != "string" {
		t.Fatalf("input.region variable = %+v", p)
	}
	var env map[string]any
	testutil.NoError(t, json.Unmarshal([]byte(create.RequestBody.Template), &env))
	vars, _ := env["variables"].(map[string]any)
	if _, ok := vars["input"].(map[string]any); !ok {
		t.Fatalf("required input object default missing: %#v", env["variables"])
	}
	specs := normalize.Normalize(mod)
	testutil.Require(t, len(specs) == 1, "specs = %d, want 1", len(specs))
	flags := map[string]string{}
	for _, p := range specs[0].Params {
		flags[p.Name] = p.Flag
	}
	testutil.Require(t, flags["input.name"] == "input-name" && flags["input.region"] == "input-region", "flags = %#v", flags)
}

func TestParse_AllowsOptionalNonLeafArg(t *testing.T) {
	const sdl = `
input AppFilter { name: String }
type Query { apps(filter: AppFilter): [App!]! }
type App { id: ID! }
`
	mod, err := parseSDL(t, sdl, []string{"apps"}, nil)
	testutil.Require(t, err == nil, "optional non-scalar argument should be allowed: %v", err)
	apps := byID(mod.Operations)["console_apps"]
	testutil.Require(t, len(apps.Parameters) == 1, "apps params = %+v, want 1", apps.Parameters)
	if p := apps.Parameters[0]; p.Name != "filter.name" || p.Required || p.Type != "string" {
		t.Fatalf("filter.name variable = %+v", p)
	}
	var env map[string]any
	testutil.NoError(t, json.Unmarshal([]byte(apps.RequestBody.Template), &env))
	if q, _ := env["query"].(string); !strings.Contains(q, "$filter: AppFilter") {
		t.Errorf("optional argument should remain query-declared: %s", q)
	}
}

func TestParse_RequiredComplexInputFieldsUseBodySchema(t *testing.T) {
	const sdl = `
input MemberInput { email: String! }
input CreateAppInput { name: String!, members: [MemberInput!]! }
type Query { ping: String }
type Mutation { createApp(input: CreateAppInput!): App! }
type App { id: ID! }
`
	mod, err := parseSDL(t, sdl, nil, []string{"createApp"})
	testutil.Require(t, err == nil, "required complex input field should use body schema: %v", err)
	create := byID(mod.Operations)["console_createApp"]
	testutil.Require(t, len(create.Parameters) == 1, "params = %+v, want only scalar leaf flag", create.Parameters)
	if p := create.Parameters[0]; p.Name != "input.name" || !p.Required {
		t.Fatalf("input.name param = %+v", p)
	}
	schema := create.RequestBody.Schema
	testutil.Require(t, schema != nil && schema.Properties["input"] != nil, "body schema = %+v, want input object", schema)
	input := rawir.Resolve(schema.Properties["input"], mod.Schemas)
	testutil.Require(t, input != nil && reflect.DeepEqual(input.Required, []string{"name", "members"}), "input required = %#v", input)
	members := input.Properties["members"]
	testutil.Require(t, members != nil && len(members.AnyOf) == 2 && members.AnyOf[0].Type == "array" && members.AnyOf[0].Items != nil, "members schema = %+v, want array item schema", members)
	member := rawir.Resolve(members.AnyOf[0].Items, mod.Schemas)
	testutil.Require(t, member != nil && reflect.DeepEqual(member.Required, []string{"email"}), "member required = %#v", member)
}

func TestParse_FailsClosedOnQueryMutationNameCollision(t *testing.T) {
	const sdl = `
type Query { app(id: ID!): App }
type Mutation { app(id: ID!): App }
type App { id: ID! }
`
	_, err := parseSDL(t, sdl, []string{"app"}, []string{"app"})
	testutil.Require(t, err != nil, "expected fail-closed error for query/mutation name collision")
	testutil.Check(t, strings.Contains(err.Error(), "collision"), "error = %v, want to mention collision", err)
}

func TestParse_FailsClosedWhenPolicyMatchesNothing(t *testing.T) {
	_, err := parseSDL(t, consoleSDL, []string{"nonexistent"}, nil)
	testutil.Require(t, err != nil, "expected error when the expose policy matches no operations")
	testutil.Check(t, strings.Contains(err.Error(), "no operations matched"), "error = %v, want to mention no operations matched", err)
}

func TestGeneratedBodySchemaPreservesGraphQLInputs(t *testing.T) {
	const sdl = `
scalar JSON
input Input { required: String!, optional: String }
type Query { probe(first: Int, input: Input, values: [Int], id: ID, custom: JSON): String }
`
	mod, err := parseSDL(t, sdl, []string{"probe"}, nil)
	testutil.NoError(t, err)
	schema := gqlparser.MustLoadSchema(&ast.Source{Input: sdl})
	query := gqlparser.MustLoadQueryWithRules(schema, queryDocument(t, mod.Operations[0]), rules.NewDefaultRules())
	spec := normalize.Normalize(mod)[0]
	for _, body := range []string{
		`{"first":null,"input":null,"values":null,"id":null,"custom":null}`,
		`{"input":{"required":"ok","optional":null},"values":[1,null,2]}`,
		`{"values":7,"id":7,"custom":{"nested":true}}`,
	} {
		var variables map[string]any
		decoder := json.NewDecoder(strings.NewReader(body))
		decoder.UseNumber()
		testutil.NoError(t, decoder.Decode(&variables))
		_, err := validator.VariableValues(schema, query.Operations[0], variables)
		testutil.NoError(t, err)
		_, err = runtime.InvokeOperation(context.Background(), spec, runtime.OperationInput{HasFile: true, FileBody: []byte(body)}, runtime.OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
		testutil.NoError(t, err)
	}
	for _, body := range []string{`{"first":true}`, `{"input":{"required":null}}`, `{"input":{"optional":"ok"}}`} {
		_, err := runtime.InvokeOperation(context.Background(), spec, runtime.OperationInput{HasFile: true, FileBody: []byte(body)}, runtime.OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
		testutil.Require(t, err != nil, "invalid GraphQL body accepted: %s", body)
	}
}
