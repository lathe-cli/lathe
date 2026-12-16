package runtime

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/lathe-cli/lathe/internal/testutil"
)

func TestSchemaGraphPatternAndNotReferences(t *testing.T) {
	ref := func(name string) *SchemaSpec { return &SchemaSpec{Ref: SchemaDefRef(name)} }
	root := ref("Node")
	defs := map[string]*SchemaSpec{
		"Node":     {PatternProperties: map[string]*SchemaSpec{"^/": ref("Item")}},
		"Item":     {Not: ref("Excluded")},
		"Excluded": {Properties: map[string]*SchemaSpec{"child": root}},
		"Unused":   {Type: "integer"},
	}
	detail := attachReachableDefs(root, defs)
	testutil.Require(t, len(detail.Defs) == 3 && detail.Defs["Unused"] == nil, "reachable definitions = %v", detail.Defs)
	merged := map[string]*SchemaSpec{
		"Node":     {PatternProperties: map[string]*SchemaSpec{"^/": ref("Item")}},
		"Item":     {Not: ref("Excluded")},
		"Excluded": {Type: "string"},
	}
	testutil.Require(t, !EqualSchemaGraphs(root, defs, root, merged), "graphs with different not targets compare equal")
	renamed := MergeSchemaDefs(merged, root, defs, func(name string, _ int) string { return name + "2" })
	testutil.Require(t, renamed.Ref == SchemaDefRef("Node2") && len(merged) == 6, "merge = %+v, %v", renamed, merged)
	testutil.Check(t, merged["Node2"].PatternProperties["^/"].Ref == SchemaDefRef("Item2") && merged["Item2"].Not.Ref == SchemaDefRef("Excluded2"), "merge did not rewrite references")
	testutil.Check(t, EqualSchemaGraphs(renamed, merged, root, defs), "merge changed the graph")
	testutil.Check(t, defs["Node"].PatternProperties["^/"].Ref == SchemaDefRef("Item") && defs["Item"].Not.Ref == SchemaDefRef("Excluded"), "merge changed the source")
}

func TestPatternPropertyBodyPaths(t *testing.T) {
	schema := &SchemaSpec{
		Type: "object",
		PatternProperties: map[string]*SchemaSpec{
			"^/":  {Ref: SchemaDefRef("Path")},
			"^x-": {Type: "array", Items: &SchemaSpec{Ref: SchemaDefRef("Path")}},
		},
		AdditionalProperties: &AdditionalPropertiesSpec{},
	}
	defs := map[string]*SchemaSpec{
		"Path": {
			Type:              "object",
			Properties:        map[string]*SchemaSpec{"count": {Type: "integer"}, "opaque": {Type: "string"}},
			PatternProperties: map[string]*SchemaSpec{"^opaque$": {Type: "string", Format: "password"}},
		},
	}
	spec := CommandSpec{Use: "create", Group: "Paths", Method: "POST", PathTpl: "/paths",
		RequestBody: &RequestBody{MediaType: "application/json", Schema: schema, Defs: defs}}
	run := func(input OperationInput) error {
		_, err := InvokeOperation(context.Background(), spec, input, OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
		return err
	}
	testutil.NoError(t, run(OperationInput{BodySets: []string{"/pets.count=1", "x-pets[0].count=2"}}))
	for _, path := range []string{"pets.count=1", "/pets.unknown=1", "x-pets.count=1", "x-pets[0].opaque=1"} {
		testutil.Check(t, run(OperationInput{BodyStringSets: []string{path}}) != nil, "unexpectedly accepted %q", path)
	}
	preview, err := InvokeOperation(context.Background(), spec, OperationInput{
		HasFile: true, FileBody: []byte(`{"/pets":{"opaque":"sample","count":3}}`),
	}, OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
	testutil.NoError(t, err)
	data, err := json.Marshal(preview.DryRun.Body)
	testutil.NoError(t, err)
	testutil.Check(t, string(data) == `{"/pets":{"count":3,"opaque":"***"}}`, "unexpected pattern field redaction")
	entry := CatalogCommand{Body: &CatalogBody{Schema: &SchemaSpec{AllOf: []*SchemaSpec{
		{Ref: SchemaDefRef("Paths")}, {Type: "object"},
	}}}}
	defs["Paths"] = schema
	bp, err := InspectCatalogBodyPath(entry, defs, "x-pets[0]")
	testutil.NoError(t, err)
	testutil.Require(t, bp.Ref == "Path" && len(bp.Fields) == 2 && bp.Fields[1].Sensitive, "body path = %+v", bp)
	field, err := InspectCatalogBodyPath(entry, defs, "/pets.count")
	testutil.NoError(t, err)
	testutil.Check(t, field.Type == "integer", "body path = %+v", field)
	schema.AdditionalProperties = &AdditionalPropertiesSpec{Allowed: true}
	testutil.NoError(t, run(OperationInput{BodyStringSets: []string{"other.any=value"}}))
	testutil.Check(t, run(OperationInput{BodySets: []string{"/pets.unknown=1"}}) != nil, "open object bypassed pattern validation")
	spec.RequestBody.Schema = &SchemaSpec{AllOf: []*SchemaSpec{schema}}
	schema.AdditionalProperties = &AdditionalPropertiesSpec{Schema: &SchemaSpec{Type: "string"}}
	testutil.NoError(t, run(OperationInput{BodySets: []string{"/pets.count=1"}, BodyStringSets: []string{"other=value"}}))
	testutil.Check(t, run(OperationInput{BodySets: []string{"other.unknown=1"}}) != nil, "ignored additionalProperties schema")
}
