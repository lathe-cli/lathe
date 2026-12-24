package normalize

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/lathe-cli/lathe/internal/codegen/rawir"
	"github.com/lathe-cli/lathe/internal/testutil"
)

func TestMultipartObjectFields_DiamondDAG(t *testing.T) {
	const depth = 40
	defs := map[string]*rawir.RawSchema{
		fmt.Sprintf("Node%d", depth): {
			Type:     "object",
			Required: []string{"file"},
			Properties: map[string]*rawir.RawSchema{
				"file": {Type: "string", Format: "binary"},
				"note": {Type: "string"},
			},
		},
	}
	for i := depth - 1; i >= 0; i-- {
		nextRef := fmt.Sprintf("%sNode%d", rawir.RefPrefix, i+1)
		defs[fmt.Sprintf("Node%d", i)] = &rawir.RawSchema{
			AllOf: []*rawir.RawSchema{
				{Ref: nextRef},
				{Ref: nextRef},
			},
		}
	}
	body := &rawir.RawRequestBody{
		Required:  true,
		MediaType: "multipart/form-data",
		Schema:    &rawir.RawSchema{Ref: rawir.RefPrefix + "Node0"},
	}

	start := time.Now()
	params, unsupported := multipartBodyParams(body, defs)
	elapsed := time.Since(start)

	testutil.Check(t, elapsed < 500*time.Millisecond, "diamond multipart DAG took %v", elapsed)
	testutil.Require(t, len(unsupported) == 0, "unsupported = %v", unsupported)
	testutil.Require(t, len(params) == 2, "params = %+v", params)
	testutil.Check(t, params[0].Name == "file" && params[0].Required && params[0].Format == "binary", "file param = %+v", params[0])
	testutil.Check(t, params[1].Name == "note" && !params[1].Required && params[1].GoType == "string", "note param = %+v", params[1])
}

func TestMultipartObjectFields_MergeOrderAndCycles(t *testing.T) {
	defs := map[string]*rawir.RawSchema{
		"Base": {
			Type:     "object",
			Required: []string{"shared", "baseOnly"},
			Properties: map[string]*rawir.RawSchema{
				"shared":   {Type: "string"},
				"baseOnly": {Type: "integer"},
			},
		},
		"Override": {
			Type:     "object",
			Required: []string{"shared", "extra"},
			Properties: map[string]*rawir.RawSchema{
				"shared": {Type: "boolean"},
				"extra":  {Type: "string"},
			},
		},
		"CycleA": {Ref: rawir.RefPrefix + "CycleB"},
		"CycleB": {Ref: rawir.RefPrefix + "CycleA"},
	}

	schema := &rawir.RawSchema{
		AllOf: []*rawir.RawSchema{
			{
				Ref:      rawir.RefPrefix + "Base",
				Type:     "object",
				Required: []string{"sibling"},
				Properties: map[string]*rawir.RawSchema{
					"shared":  {Type: "integer"},
					"sibling": {Type: "string"},
				},
			},
			{Ref: rawir.RefPrefix + "Base"},
			{Ref: rawir.RefPrefix + "Override"},
		},
	}

	params, unsupported := multipartBodyParams(&rawir.RawRequestBody{
		MediaType: "multipart/form-data",
		Schema:    schema,
	}, defs)
	testutil.Require(t, len(unsupported) == 0, "unsupported = %v", unsupported)
	got := map[string]string{}
	var required []string
	for _, p := range params {
		got[p.Name] = p.GoType
		if p.Required {
			required = append(required, p.Name)
		}
	}
	testutil.Check(t, got["shared"] == "string", "shared GoType = %q, want string from Base", got["shared"])
	testutil.Check(t, got["baseOnly"] == "int64", "baseOnly GoType = %q, want int64", got["baseOnly"])
	testutil.Check(t, got["sibling"] == "string", "sibling GoType = %q, want string", got["sibling"])
	testutil.Check(t, got["extra"] == "string", "extra GoType = %q, want string", got["extra"])
	testutil.Check(t, slices.Equal(required, []string{"baseOnly", "extra", "shared", "sibling"}), "required = %v", required)

	baseParams, _ := multipartBodyParams(&rawir.RawRequestBody{
		MediaType: "multipart/form-data",
		Schema:    &rawir.RawSchema{Ref: rawir.RefPrefix + "Base"},
	}, defs)
	testutil.Require(t, len(baseParams) == 2, "memoized Base mutated: %+v", baseParams)

	cycleParams, _ := multipartBodyParams(&rawir.RawRequestBody{
		MediaType: "multipart/form-data",
		Schema:    &rawir.RawSchema{Ref: rawir.RefPrefix + "CycleA"},
	}, defs)
	testutil.Require(t, len(cycleParams) == 0, "cycle should produce no params, got %+v", cycleParams)
}
