package render

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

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
	testutil.NoError(t, RenderModule("cloudtower", "occtl", specs, nil))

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
	testutil.NoError(t, RenderWorkflows(wfSpecs))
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
}
