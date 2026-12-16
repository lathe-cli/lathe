package runtime

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/lathe-cli/lathe/internal/testutil"
)

func buildCliqueSchemaDefs(n int, extraField string) map[string]*SchemaSpec {
	defs := make(map[string]*SchemaSpec, n)
	for i := range n {
		props := make(map[string]*SchemaSpec, n+1)
		props["id"] = &SchemaSpec{Type: "string"}
		for j := range n {
			props[fmt.Sprintf("ref_%d", j)] = &SchemaSpec{Ref: SchemaDefRef(fmt.Sprintf("Node%d", j))}
		}
		if i == n-1 && extraField != "" {
			props[extraField] = &SchemaSpec{Type: "integer"}
		}
		defs[fmt.Sprintf("Node%d", i)] = &SchemaSpec{
			Type:       "object",
			Properties: props,
		}
	}
	return defs
}

func TestBuildCatalog_DenseCyclicGraphMemoizedAndDetectsCollisions(t *testing.T) {
	const nodeCount = 60
	const cmdCount = 120
	sharedDefs := buildCliqueSchemaDefs(nodeCount, "")
	modifiedDefs := buildCliqueSchemaDefs(nodeCount, "svc2_only")

	svc1Specs := make([]CommandSpec, 0, cmdCount)
	for i := range cmdCount {
		svc1Specs = append(svc1Specs, CommandSpec{
			Group:       "Items",
			OperationID: fmt.Sprintf("GetItem%d", i),
			Use:         fmt.Sprintf("get-item-%d", i),
			Method:      "POST",
			PathTpl:     fmt.Sprintf("/items/%d", i),
			RequestBody: &RequestBody{
				MediaType: "application/json",
				Schema: &SchemaSpec{
					Type: "object",
					Properties: map[string]*SchemaSpec{
						"where": {Ref: SchemaDefRef(fmt.Sprintf("Node%d", i%nodeCount))},
					},
				},
				Defs: sharedDefs,
			},
		})
	}

	svc2Specs := []CommandSpec{{
		Group:       "Other",
		OperationID: "GetOther",
		Use:         "get-other",
		Method:      "POST",
		PathTpl:     "/other",
		RequestBody: &RequestBody{
			MediaType: "application/json",
			Schema: &SchemaSpec{
				Type: "object",
				Properties: map[string]*SchemaSpec{
					"where": {Ref: SchemaDefRef("Node0")},
				},
			},
			Defs: modifiedDefs,
		},
	}}

	root := &cobra.Command{Use: "demo"}
	testutil.NoError(t, Build(root, "svc1", svc1Specs))
	testutil.NoError(t, Build(root, "svc2", svc2Specs))

	start := time.Now()
	cat := BuildCatalog(root, CatalogOptions{CLIName: "demo"})
	elapsed := time.Since(start)

	testutil.Check(t, elapsed < 2*time.Second, "BuildCatalog took %v on dense cyclic graph", elapsed)
	testutil.Require(t, len(cat.Defs) == nodeCount*2, "len(cat.Defs) = %d, want %d", len(cat.Defs), nodeCount*2)
	_, hasSvc1 := cat.Defs["Node0"]
	_, hasSvc2 := cat.Defs["svc2.Node0"]
	testutil.Check(t, hasSvc1 && hasSvc2, "expected both Node0 and svc2.Node0, got hasSvc1=%v hasSvc2=%v", hasSvc1, hasSvc2)
	testutil.Check(t, cat.Defs["Node59"].Properties["svc2_only"] == nil, "svc1 Node59 mutated")
	testutil.Check(t, cat.Defs["svc2.Node59"].Properties["svc2_only"] != nil, "svc2 Node59 missing svc2_only")
}

func TestValidateStaticBodySchema_InstanceScopedDefsFastColdValidation(t *testing.T) {
	defs := buildCliqueSchemaDefs(60, "")
	spec := CommandSpec{
		Group:       "Items",
		OperationID: "GetItems",
		Use:         "get-items",
		Method:      "POST",
		PathTpl:     "/items",
		RequestBody: &RequestBody{
			MediaType: "application/json",
			Schema: &SchemaSpec{
				Type: "object",
				Properties: map[string]*SchemaSpec{
					"where": {Ref: SchemaDefRef("Node0")},
				},
			},
			Defs: defs,
		},
	}

	staticSchemaCache = sync.Map{}
	start := time.Now()
	err := validateStaticBodySchema(spec, map[string]any{
		"where": map[string]any{"id": "ok"},
	})
	elapsed := time.Since(start)
	testutil.NoError(t, err)
	testutil.Check(t, elapsed < 200*time.Millisecond, "cold validation took %v", elapsed)

	staticSchemaCache = sync.Map{}
	err = validateStaticBodySchema(spec, map[string]any{
		"where": map[string]any{
			"ref_1": map[string]any{
				"ref_2": map[string]any{
					"id": 123,
				},
			},
		},
	})
	testutil.Require(t, err != nil, "expected type mismatch error on nested ref_1.ref_2.id")
	testutil.Check(t, strings.Contains(err.Error(), "#/where/ref_1/ref_2/id"), "err = %v", err)

	branchDefs := map[string]*SchemaSpec{
		"Node": {
			AnyOf: []*SchemaSpec{
				{
					Type: "object",
					Properties: map[string]*SchemaSpec{
						"next": {Ref: SchemaDefRef("Node")},
						"leaf": {Type: "string"},
					},
					AdditionalProperties: &AdditionalPropertiesSpec{Allowed: true, Schema: &SchemaSpec{Ref: SchemaDefRef("Node")}},
				},
				{
					Type: "object",
					Properties: map[string]*SchemaSpec{
						"next": {Ref: SchemaDefRef("Node")},
						"leaf": {Type: "string"},
					},
				},
			},
		},
	}
	branchSpec := CommandSpec{
		Group:       "Tree",
		OperationID: "Walk",
		Use:         "walk",
		Method:      "POST",
		PathTpl:     "/walk",
		RequestBody: &RequestBody{
			MediaType: "application/json",
			Schema:    &SchemaSpec{Ref: SchemaDefRef("Node")},
			Defs:      branchDefs,
		},
	}
	nested := map[string]any{"leaf": 123}
	for range 50 {
		nested = map[string]any{"next": nested}
	}
	staticSchemaCache = sync.Map{}
	attachStart := time.Now()
	pruned := attachInstanceDefs(branchSpec.RequestBody.Schema, branchSpec.RequestBody.Defs, nested)
	attachElapsed := time.Since(attachStart)
	testutil.Check(t, attachElapsed < 50*time.Millisecond, "branching 50-level attachInstanceDefs took %v", attachElapsed)
	testutil.Require(t, pruned != nil && pruned.Defs["Node"] != nil, "expected Node in pruned defs")

	shallowNested := map[string]any{"leaf": 123}
	for range 6 {
		shallowNested = map[string]any{"next": shallowNested}
	}
	allOfDefs := map[string]*SchemaSpec{
		"Node": {
			AllOf: []*SchemaSpec{
				{
					Type: "object",
					Properties: map[string]*SchemaSpec{
						"next": {Ref: SchemaDefRef("Node")},
						"leaf": {Type: "string"},
					},
				},
				{
					Type: "object",
					Properties: map[string]*SchemaSpec{
						"next": {Ref: SchemaDefRef("Node")},
					},
					AdditionalProperties: &AdditionalPropertiesSpec{Allowed: true, Schema: &SchemaSpec{Ref: SchemaDefRef("Node")}},
				},
			},
		},
	}
	allOfSpec := CommandSpec{
		Group:       "Tree",
		OperationID: "WalkAllOf",
		Use:         "walk-allof",
		Method:      "POST",
		PathTpl:     "/walk-allof",
		RequestBody: &RequestBody{
			MediaType: "application/json",
			Schema:    &SchemaSpec{Ref: SchemaDefRef("Node")},
			Defs:      allOfDefs,
		},
	}
	branchStart := time.Now()
	err = validateStaticBodySchema(allOfSpec, shallowNested)
	branchElapsed := time.Since(branchStart)
	testutil.Check(t, branchElapsed < 200*time.Millisecond, "branching allOf validation took %v", branchElapsed)
	testutil.Require(t, err != nil, "expected leaf type error at depth 6")
}
