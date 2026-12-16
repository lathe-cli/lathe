package normalize

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/lathe-cli/lathe/internal/codegen/rawir"
	"github.com/lathe-cli/lathe/internal/testutil"
	"github.com/lathe-cli/lathe/pkg/runtime"
)

func TestNormalize_DenseCyclicWhereInputDAG(t *testing.T) {
	const count = 60
	schemas := make(map[string]*rawir.RawSchema, count)
	for i := 0; i < count; i++ {
		name := fmt.Sprintf("Entity%02dWhereInput", i)
		props := map[string]*rawir.RawSchema{
			"id":   {Type: "string"},
			"name": {Type: "string"},
			"AND":  {Type: "array", Items: &rawir.RawSchema{Ref: rawir.RefPrefix + name}},
			"NOT":  {Ref: rawir.RefPrefix + name},
		}
		for j := 0; j < count; j++ {
			props[fmt.Sprintf("rel_%02d", j)] = &rawir.RawSchema{Ref: fmt.Sprintf("%sEntity%02dWhereInput", rawir.RefPrefix, j)}
		}
		schemas[name] = &rawir.RawSchema{Type: "object", Properties: props}
	}
	ops := make([]rawir.RawOperation, 0, count)
	for i := 0; i < count; i++ {
		name := fmt.Sprintf("Entity%02dWhereInput", i)
		ops = append(ops, rawir.RawOperation{
			Group:       "Entities",
			OperationID: fmt.Sprintf("getEntities%02d", i),
			Method:      "POST",
			Path:        fmt.Sprintf("/get-entities-%02d", i),
			RequestBody: &rawir.RawRequestBody{
				Required:  true,
				MediaType: "application/json",
				Schema:    &rawir.RawSchema{Type: "object", Properties: map[string]*rawir.RawSchema{"where": {Ref: rawir.RefPrefix + name}}},
			},
			Responses: map[string]*rawir.RawResponse{
				"200": {MediaType: "application/json", Schema: &rawir.RawSchema{Type: "array", Items: &rawir.RawSchema{Ref: rawir.RefPrefix + name}}},
			},
		})
	}
	start := time.Now()
	specs := Normalize(&rawir.RawModule{Name: "dense", Operations: ops, Schemas: schemas})
	elapsed := time.Since(start)
	testutil.Require(t, len(specs) == count, "specs = %d, want %d", len(specs), count)
	testutil.Require(t, len(specs[0].RequestBody.Defs) == count, "defs = %d, want %d", len(specs[0].RequestBody.Defs), count)
	testutil.Check(t, elapsed < 2*time.Second, "dense cyclic DAG normalization took %v", elapsed)
}

func TestExpandJSONBodyFlagsWithPaths_CyclicAndScoped(t *testing.T) {
	defs := map[string]*runtime.SchemaSpec{
		"VmWhereInput": {
			Type: "object",
			Properties: map[string]*runtime.SchemaSpec{
				"id":      {Type: "string"},
				"name":    {Type: "string"},
				"cluster": {Ref: "#/$defs/ClusterWhereInput"},
				"AND":     {Type: "array", Items: &runtime.SchemaSpec{Ref: "#/$defs/VmWhereInput"}},
			},
		},
		"ClusterWhereInput": {
			Type: "object",
			Properties: map[string]*runtime.SchemaSpec{
				"name": {Type: "string"},
				"vms":  {Ref: "#/$defs/VmWhereInput"},
			},
		},
	}
	spec := runtime.CommandSpec{
		Use: "get-vms", Method: "POST",
		RequestBody: &runtime.RequestBody{
			MediaType: "application/json",
			Schema: &runtime.SchemaSpec{
				Type: "object",
				Properties: map[string]*runtime.SchemaSpec{
					"first":   {Type: "integer"},
					"orderBy": {Type: "string"},
					"where":   {Ref: "#/$defs/VmWhereInput"},
				},
			},
			Defs: defs,
		},
	}
	params, setOnly, err := ExpandJSONBodyFlagsWithPaths(spec, []string{"first", "where.*", "where.cluster.name"})
	testutil.Require(t, err == nil, "ExpandJSONBodyFlagsWithPaths: %v", err)
	flags := map[string]bool{}
	for _, p := range params {
		flags[p.Flag] = true
	}
	for _, want := range []string{"first", "where-id", "where-name", "where-cluster-name"} {
		testutil.Check(t, flags[want], "missing flag %q in %v", want, flags)
	}
	testutil.Check(t, !flags["order-by"], "unselected field order-by should not be expanded")
	testutil.Check(t, len(setOnly) <= 2, "setOnly should stay compact, got %v", setOnly)

	_, _, err = ExpandJSONBodyFlagsWithPaths(spec, []string{"first", "where.nonexistent"})
	testutil.Require(t, err != nil && strings.Contains(err.Error(), "where.nonexistent"), "err = %v", err)
}

func TestExpandJSONBodyFlags_NeverCapsTopLevelScalars(t *testing.T) {
	props := map[string]*runtime.SchemaSpec{
		"aNested": {
			Type:       "object",
			Properties: map[string]*runtime.SchemaSpec{},
		},
	}
	for i := range 60 {
		props["aNested"].Properties[fmt.Sprintf("n%02d", i)] = &runtime.SchemaSpec{Type: "string"}
	}
	for i := range 70 {
		props[fmt.Sprintf("zField%02d", i)] = &runtime.SchemaSpec{Type: "string"}
	}
	spec := runtime.CommandSpec{
		Group: "Items", Use: "create", Method: "POST", PathTpl: "/items",
		RequestBody: &runtime.RequestBody{
			Required:  true,
			MediaType: "application/json",
			Schema:    &runtime.SchemaSpec{Type: "object", Properties: props},
		},
	}
	params, _, err := ExpandJSONBodyFlags(spec)
	testutil.Require(t, err == nil, "ExpandJSONBodyFlags: %v", err)
	topCount := 0
	nestedCount := 0
	for _, p := range params {
		if p.NestedBody {
			nestedCount++
		} else {
			topCount++
		}
	}
	testutil.Check(t, topCount == 70, "top-level scalar count = %d, want 70", topCount)
	testutil.Check(t, nestedCount == 60, "nested count = %d, want 60", nestedCount)
}

func TestCompilePatternAndNotGraph(t *testing.T) {
	ref := func(name string) *rawir.RawSchema { return &rawir.RawSchema{Ref: rawir.RefPrefix + name} }
	defs := map[string]*rawir.RawSchema{
		"Root": {PatternProperties: map[string]*rawir.RawSchema{"^/": ref("Path")}},
		"Path": {Not: ref("Root")},
		"Base": {Type: "object"},
	}
	for _, request := range []bool{true, false} {
		builder := newSchemaGraphBuilder(defs, request)
		for _, sibling := range []*rawir.RawSchema{defs["Root"], defs["Path"]} {
			s := *sibling
			s.Ref = rawir.RefPrefix + "Base"
			compiled := builder.compile(&s)
			testutil.Require(t, len(compiled.AllOf) == 2 && schemaUsesDefs(compiled.AllOf[1]), "lost a reference sibling: %+v", compiled)
		}
		testutil.Require(t, len(builder.defs) == 3 && builder.defs["Root"].PatternProperties["^/"].Ref == runtime.SchemaDefRef("Path") && builder.defs["Path"].Not.Ref == runtime.SchemaDefRef("Root"), "incomplete graph: %+v", builder.defs)
	}
}
