package render

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lathe-cli/lathe/internal/overlay"
	"github.com/lathe-cli/lathe/internal/testutil"
	"github.com/lathe-cli/lathe/pkg/runtime"
)

func TestRenderModuleAndWorkflows_SharedDefsAndGofmtS(t *testing.T) {
	chdirWithGoMod(t)
	defs := map[string]*runtime.SchemaSpec{
		"VmWhereInput": {
			Type: "object",
			Properties: map[string]*runtime.SchemaSpec{
				"name": {Type: "string"},
				"AND":  {Type: "array", Items: &runtime.SchemaSpec{Ref: "#/$defs/VmWhereInput"}},
			},
		},
	}
	specs := []runtime.CommandSpec{{
		Group: "VM", Use: "get-vms", OperationID: "getVms", Method: "POST", PathTpl: "/get-vms",
		Mutation: runtime.MutationRead,
		RequestBody: &runtime.RequestBody{
			Required:    true,
			EmptyObject: true,
			MediaType:   "application/json",
			Schema:      &runtime.SchemaSpec{Type: "object", Properties: map[string]*runtime.SchemaSpec{"where": {Ref: "#/$defs/VmWhereInput"}}},
			Defs:        defs,
		},
	}}
	testutil.NoError(t, writeTestModule("cloudtower", "occtl", specs, nil))

	genPath := filepath.Join(GeneratedRoot, "cloudtower", "cloudtower_gen.go")
	raw, err := os.ReadFile(genPath)
	testutil.NoError(t, err)
	testutil.Check(t, strings.Contains(string(raw), "var schemaDefs = map[string]*runtime.SchemaSpec{"), "missing shared schemaDefs:\n%s", raw)
	testutil.Check(t, strings.Contains(string(raw), "Defs:        schemaDefs,") || strings.Contains(string(raw), "Defs: schemaDefs,"), "missing Defs reference:\n%s", raw)

	wfSpecs := []runtime.WorkflowSpec{{
		Use: "inspect-vms", Short: "Inspect VMs",
		Steps: []runtime.WorkflowStepSpec{
			{ID: "a", Operation: specs[0]},
			{ID: "b", Operation: runtime.CommandSpec{
				Group: "VM", Use: "other", Method: "POST", PathTpl: "/other",
				RequestBody: &runtime.RequestBody{
					MediaType: "application/json",
					Schema:    &runtime.SchemaSpec{Ref: "#/$defs/VmWhereInput"},
					Defs: map[string]*runtime.SchemaSpec{
						"VmWhereInput": {Type: "object", Properties: map[string]*runtime.SchemaSpec{"id": {Type: "integer"}}},
					},
				},
			}},
		},
	}}
	var wfOut Output
	testutil.NoError(t, wfOut.Workflows(wfSpecs))
	testutil.NoError(t, wfOut.Write())
	wfPath := filepath.Join(WorkflowsDir, "workflows_gen.go")
	wfRaw, err := os.ReadFile(wfPath)
	testutil.NoError(t, err)
	testutil.Check(t, strings.Contains(string(wfRaw), "VmWhereInput__wf_2"), "workflow conflicting defs not disambiguated:\n%s", wfRaw)

	cmd := exec.Command("gofmt", "-s", "-l", genPath, wfPath)
	var out bytes.Buffer
	cmd.Stdout = &out
	testutil.NoError(t, cmd.Run())
	testutil.Check(t, strings.TrimSpace(out.String()) == "", "gofmt -s reported changes on generated files: %q", out.String())
}

func TestOverlayDefaultsCommandsEmptyObjectAndFormats(t *testing.T) {
	trueVal := true
	falseVal := false
	zero := 0
	specs := []runtime.CommandSpec{
		{
			Group: "VM", Use: "get-vms", OperationID: "getVms", Method: "POST", PathTpl: "/get-vms",
			RequestBody: &runtime.RequestBody{
				Required:  true,
				MediaType: "application/json",
				Schema: &runtime.SchemaSpec{
					Type: "object",
					Properties: map[string]*runtime.SchemaSpec{
						"first": {Type: "integer"},
						"where": {Type: "object", Properties: map[string]*runtime.SchemaSpec{"name": {Type: "string"}}},
					},
				},
			},
			Output: runtime.OutputHints{DefaultColumns: []string{"name", "memory", "cpu"}},
		},
		{
			Group: "VM", Use: "get-detail", OperationID: "getDetail", Method: "POST", PathTpl: "/get-detail",
			RequestBody: &runtime.RequestBody{
				Required:  true,
				MediaType: "application/json",
				Schema: &runtime.SchemaSpec{
					Type:       "object",
					Required:   []string{"id"},
					Properties: map[string]*runtime.SchemaSpec{"id": {Type: "string"}},
				},
			},
		},
	}
	mod := overlay.Module{
		Defaults: overlay.Defaults{
			Commands: []overlay.CommandDefaultsOverride{{
				MatchCommands: []string{"get-*"},
				Mutation:      "read",
				Body:          &overlay.BodyOverride{EmptyObject: &trueVal},
			}},
		},
		Formats: map[string]overlay.ColumnFormatOverride{
			"gib_int": {Preset: "bytes", Precision: &zero},
		},
		Commands: map[string]overlay.Override{
			"get-vms": {
				Body: &overlay.BodyOverride{Flags: overlay.BodyFlagsPaths("first", "where.name")},
				Output: &overlay.OutputOverride{
					ColumnFormats: map[string]overlay.ColumnFormatOverride{
						"memory": {Preset: "gib_int"},
						"cpu":    {Preset: "hz"},
					},
				},
			},
			"get-detail": {
				Body: &overlay.BodyOverride{EmptyObject: &falseVal},
			},
		},
	}
	testutil.NoError(t, ValidateOverlayModule(specs, mod))
	merged, err := MergeOverlayModule(specs, mod)
	testutil.NoError(t, err)
	testutil.Check(t, merged[0].Mutation == runtime.MutationRead && merged[0].RequestBody.EmptyObject, "get-vms = %+v", merged[0])
	testutil.Check(t, len(merged[0].Params) == 2, "get-vms params = %+v", merged[0].Params)
	testutil.Check(t, merged[0].Output.ColumnFormats["memory"].Kind == "scaled_number" && merged[0].Output.ColumnFormats["memory"].Base == 1024 && merged[0].Output.ColumnFormats["memory"].MaxFractionDigits == 0, "memory format = %+v", merged[0].Output.ColumnFormats["memory"])
	testutil.Check(t, merged[1].Mutation == runtime.MutationRead && !merged[1].RequestBody.EmptyObject, "get-detail = %+v", merged[1])

	badWrite := overlay.Module{
		Commands: map[string]overlay.Override{
			"get-vms": {Mutation: "write", Body: &overlay.BodyOverride{EmptyObject: &trueVal}},
		},
	}
	err = ValidateOverlayModule(specs, badWrite)
	testutil.Require(t, err != nil && strings.Contains(err.Error(), "mutation: read"), "err = %v", err)

	badCycle := overlay.Module{
		Formats: map[string]overlay.ColumnFormatOverride{
			"a": {Preset: "b"},
			"b": {Preset: "a"},
		},
	}
	err = ValidateOverlayModule(specs, badCycle)
	testutil.Require(t, err != nil && strings.Contains(err.Error(), "cycle"), "err = %v", err)

	allOfRequiredSpecs := []runtime.CommandSpec{{
		Group: "VM", Use: "get-allof", Method: "POST", PathTpl: "/get-allof",
		RequestBody: &runtime.RequestBody{
			Required:  true,
			MediaType: "application/json",
			Schema: &runtime.SchemaSpec{
				Type:  "object",
				AllOf: []*runtime.SchemaSpec{{Ref: "#/$defs/BaseReq"}},
			},
			Defs: map[string]*runtime.SchemaSpec{
				"BaseReq": {Type: "object", Required: []string{"cluster_id"}, Properties: map[string]*runtime.SchemaSpec{"cluster_id": {Type: "string"}}},
			},
		},
	}}
	badAllOf := overlay.Module{
		Commands: map[string]overlay.Override{
			"get-allof": {Mutation: "read", Body: &overlay.BodyOverride{EmptyObject: &trueVal}},
		},
	}
	err = ValidateOverlayModule(allOfRequiredSpecs, badAllOf)
	testutil.Require(t, err != nil && strings.Contains(err.Error(), "cluster_id"), "allOf required must reject empty_object, got %v", err)

	diamondDefs := map[string]*runtime.SchemaSpec{
		"S40": {Type: "object", Required: []string{"leaf_id"}, Properties: map[string]*runtime.SchemaSpec{"leaf_id": {Type: "string"}}},
	}
	for i := 39; i >= 0; i-- {
		nextRef := fmt.Sprintf("#/$defs/S%d", i+1)
		diamondDefs[fmt.Sprintf("S%d", i)] = &runtime.SchemaSpec{
			AllOf: []*runtime.SchemaSpec{
				{AllOf: []*runtime.SchemaSpec{{Ref: nextRef}}},
				{AllOf: []*runtime.SchemaSpec{{Ref: nextRef}}},
			},
		}
	}
	diamondSpecs := []runtime.CommandSpec{{
		Group: "VM", Use: "get-diamond", Method: "POST", PathTpl: "/get-diamond",
		RequestBody: &runtime.RequestBody{
			Required:  true,
			MediaType: "application/json",
			Schema:    &runtime.SchemaSpec{Type: "object", AllOf: []*runtime.SchemaSpec{{Ref: "#/$defs/S0"}}},
			Defs:      diamondDefs,
		},
	}}
	start := time.Now()
	err = ValidateOverlayModule(diamondSpecs, overlay.Module{
		Commands: map[string]overlay.Override{
			"get-diamond": {Mutation: "read", Body: &overlay.BodyOverride{EmptyObject: &trueVal}},
		},
	})
	elapsed := time.Since(start)
	testutil.Check(t, elapsed < 500*time.Millisecond, "diamond allOf empty_object check took %v", elapsed)
	testutil.Require(t, err != nil && strings.Contains(err.Error(), "leaf_id"), "diamond allOf required must reject empty_object, got %v", err)
}

func TestCollectWorkflowSchemaDefs_WrapperCollisionPreservesStepA(t *testing.T) {
	stepA := runtime.WorkflowStepSpec{
		ID: "a",
		Operation: runtime.CommandSpec{
			Group: "A", Use: "run", Method: "POST", PathTpl: "/a",
			RequestBody: &runtime.RequestBody{
				MediaType: "application/json",
				Schema:    &runtime.SchemaSpec{Ref: "#/$defs/Node"},
				Defs: map[string]*runtime.SchemaSpec{
					"Node":   {Type: "object", Properties: map[string]*runtime.SchemaSpec{"filter": {Ref: "#/$defs/Filter"}}},
					"Filter": {Type: "object", Properties: map[string]*runtime.SchemaSpec{"a": {Type: "string"}}},
				},
			},
		},
	}
	stepB := runtime.WorkflowStepSpec{
		ID: "b",
		Operation: runtime.CommandSpec{
			Group: "B", Use: "run", Method: "POST", PathTpl: "/b",
			RequestBody: &runtime.RequestBody{
				MediaType: "application/json",
				Schema:    &runtime.SchemaSpec{Ref: "#/$defs/Node"},
				Defs: map[string]*runtime.SchemaSpec{
					"Node":   {Type: "object", Properties: map[string]*runtime.SchemaSpec{"filter": {Ref: "#/$defs/Filter"}}},
					"Filter": {Type: "object", Properties: map[string]*runtime.SchemaSpec{"b": {Type: "integer"}}},
				},
			},
		},
	}
	wfs, defs := collectWorkflowSchemaDefs([]runtime.WorkflowSpec{{Use: "wf", Steps: []runtime.WorkflowStepSpec{stepA, stepB}}})
	testutil.Require(t, len(wfs) == 1 && len(defs) == 4, "defs = %#v", defs)
	testutil.Check(t, runtime.EqualSchemaGraphs(stepA.Operation.RequestBody.Schema, stepA.Operation.RequestBody.Defs, wfs[0].Steps[0].Operation.RequestBody.Schema, defs), "step A schema graph corrupted")
	testutil.Check(t, runtime.EqualSchemaGraphs(stepB.Operation.RequestBody.Schema, stepB.Operation.RequestBody.Defs, wfs[0].Steps[1].Operation.RequestBody.Schema, defs), "step B schema graph corrupted")
}

func TestOverlayDefaultsCommands_BodyFlagsSubsetAndZeroMatchValidation(t *testing.T) {
	specs := []runtime.CommandSpec{
		{
			Group: "VM", Use: "get-vms", Method: "POST", PathTpl: "/get-vms",
			RequestBody: &runtime.RequestBody{
				Required:  true,
				MediaType: "application/json",
				Schema: &runtime.SchemaSpec{
					Type: "object",
					Properties: map[string]*runtime.SchemaSpec{
						"first": {Type: "integer"},
						"where": {
							Type: "object",
							Properties: map[string]*runtime.SchemaSpec{
								"id":   {Type: "string"},
								"name": {Type: "string"},
							},
						},
					},
				},
			},
		},
		{
			Group: "Storage", Use: "get-luns", Method: "POST", PathTpl: "/get-luns",
			RequestBody: &runtime.RequestBody{
				Required:  true,
				MediaType: "application/json",
				Schema: &runtime.SchemaSpec{
					Type: "object",
					Properties: map[string]*runtime.SchemaSpec{
						"first": {Type: "integer"},
						"where": {
							Type: "object",
							Properties: map[string]*runtime.SchemaSpec{
								"id": {Type: "string"},
							},
						},
					},
				},
			},
		},
		{
			Group: "VM", Use: "get-detail", Method: "POST", PathTpl: "/get-detail",
			RequestBody: &runtime.RequestBody{
				Required:  true,
				MediaType: "application/json",
				Schema: &runtime.SchemaSpec{
					Type:       "object",
					Properties: map[string]*runtime.SchemaSpec{"id": {Type: "string"}},
				},
			},
		},
	}

	mod := overlay.Module{
		Defaults: overlay.Defaults{
			Commands: []overlay.CommandDefaultsOverride{{
				MatchCommands: []string{"get-*"},
				Mutation:      "read",
				Body:          &overlay.BodyOverride{Flags: overlay.BodyFlagsPaths("first", "where.id", "where.name")},
			}},
		},
	}
	testutil.NoError(t, ValidateOverlayModule(specs, mod))
	merged, err := MergeOverlayModule(specs, mod)
	testutil.NoError(t, err)
	testutil.Check(t, len(merged[0].Params) == 3, "get-vms params = %+v, want 3", merged[0].Params)
	testutil.Check(t, len(merged[1].Params) == 2, "get-luns params = %+v, want 2", merged[1].Params)
	testutil.Check(t, len(merged[2].Params) == 0, "get-detail params = %+v, want 0", merged[2].Params)

	typoMod := overlay.Module{
		Defaults: overlay.Defaults{
			Commands: []overlay.CommandDefaultsOverride{{
				MatchCommands: []string{"get-*"},
				Body:          &overlay.BodyOverride{Flags: overlay.BodyFlagsPaths("first", "where.nmae")},
			}},
		},
	}
	err = ValidateOverlayModule(specs, typoMod)
	testutil.Require(t, err != nil && strings.Contains(err.Error(), "defaults.commands[0]") && strings.Contains(err.Error(), "where.nmae"), "typo defaults err = %v", err)

	noMatchMod := overlay.Module{
		Defaults: overlay.Defaults{
			Commands: []overlay.CommandDefaultsOverride{{
				MatchCommands: []string{"gte-*"},
				Mutation:      "read",
			}},
		},
	}
	err = ValidateOverlayModule(specs, noMatchMod)
	testutil.Require(t, err != nil && strings.Contains(err.Error(), "match_commands matched no operations"), "no-match defaults err = %v", err)

	demoteMod := overlay.Module{
		Defaults: overlay.Defaults{
			Commands: []overlay.CommandDefaultsOverride{{
				MatchCommands: []string{"get-*"},
				Body:          &overlay.BodyOverride{Flags: overlay.BodyFlagsPaths("first", "where.name")},
			}},
		},
		Commands: map[string]overlay.Override{
			"get-vms": {
				Params: map[string]overlay.ParamOverride{
					"first": {Flag: "where-name"},
				},
			},
		},
	}
	err = ValidateOverlayModule(specs, demoteMod)
	testutil.Require(t, err != nil && strings.Contains(err.Error(), "where.name"), "demoted-only-match defaults err = %v", err)

	strictCmdMod := overlay.Module{
		Commands: map[string]overlay.Override{
			"get-luns": {Body: &overlay.BodyOverride{Flags: overlay.BodyFlagsPaths("first", "where.name")}},
		},
	}
	err = ValidateOverlayModule(specs, strictCmdMod)
	testutil.Require(t, err != nil && strings.Contains(err.Error(), "where.name"), "strict per-command err = %v", err)
}
