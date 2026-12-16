package lathe

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/lathe-cli/lathe/internal/testutil"
	"github.com/lathe-cli/lathe/pkg/config"
	"github.com/lathe-cli/lathe/pkg/runtime"
)

func TestCommandsShowBodyPath(t *testing.T) {
	defs := map[string]*runtime.SchemaSpec{
		"VmWhereInput": {
			Type: "object",
			Properties: map[string]*runtime.SchemaSpec{
				"name":    {Type: "string", Description: "VM name"},
				"cluster": {Ref: "#/$defs/ClusterWhereInput"},
			},
		},
		"ClusterWhereInput": {
			Type: "object",
			Properties: map[string]*runtime.SchemaSpec{
				"id":   {Type: "string"},
				"name": {Type: "string"},
			},
		},
	}
	spec := runtime.CommandSpec{
		Group: "VM", Use: "get-vms", Method: "POST", PathTpl: "/get-vms",
		Mutation: runtime.MutationRead,
		RequestBody: &runtime.RequestBody{
			Required:    true,
			EmptyObject: true,
			MediaType:   "application/json",
			Schema: &runtime.SchemaSpec{
				Type:       "object",
				Properties: map[string]*runtime.SchemaSpec{"where": {Ref: "#/$defs/VmWhereInput"}},
			},
			Defs: defs,
		},
	}
	manifest := &config.Manifest{CLI: config.CLIInfo{Name: "occtl", HostEnv: "OCCTL_HOST", ConfigDirEnv: "OCCTL_CONFIG_DIR"}}
	newTestApp := func() *bytes.Buffer {
		return &bytes.Buffer{}
	}

	out := newTestApp()
	app := NewApp(manifest)
	testutil.NoError(t, runtime.BuildFlat(app, "occtl", []runtime.CommandSpec{spec}))
	app.SetOut(out)
	app.SetErr(&bytes.Buffer{})
	app.SetArgs([]string{"commands", "show", "vm", "get-vms", "--body-path", "where.cluster", "--json"})
	testutil.NoError(t, app.Execute())

	var bp runtime.CatalogBodyPath
	testutil.NoError(t, json.Unmarshal(out.Bytes(), &bp))
	testutil.Require(t, bp.Ref == "ClusterWhereInput" && bp.BodyPath == "where.cluster" && len(bp.Fields) == 2, "bp = %+v", bp)

	tableOut := newTestApp()
	app2 := NewApp(manifest)
	testutil.NoError(t, runtime.BuildFlat(app2, "occtl", []runtime.CommandSpec{spec}))
	app2.SetOut(tableOut)
	app2.SetErr(&bytes.Buffer{})
	app2.SetArgs([]string{"commands", "show", "vm", "get-vms", "--body-path", "where.cluster", "-o", "table"})
	testutil.NoError(t, app2.Execute())
	testutil.Check(t, strings.Contains(tableOut.String(), "ClusterWhereInput") && strings.Contains(tableOut.String(), "where.cluster.name"), "table = %s", tableOut.String())

	app3 := NewApp(manifest)
	testutil.NoError(t, runtime.BuildFlat(app3, "occtl", []runtime.CommandSpec{spec}))
	app3.SetOut(&bytes.Buffer{})
	app3.SetErr(&bytes.Buffer{})
	app3.SetArgs([]string{"commands", "show", "vm", "get-vms", "--body-path", "where.doesnotexist", "--json"})
	err := app3.Execute()
	testutil.Require(t, err != nil, "expected error for missing body path")

	verifyOut := newTestApp()
	app4 := NewApp(manifest)
	testutil.NoError(t, runtime.BuildFlat(app4, "occtl", []runtime.CommandSpec{spec}))
	app4.SetOut(verifyOut)
	app4.SetErr(&bytes.Buffer{})
	app4.SetArgs([]string{"__lathe", "verify", "--json"})
	testutil.NoError(t, app4.Execute())
	testutil.Check(t, strings.Contains(verifyOut.String(), `"ok": true`), "verify = %s", verifyOut.String())

	multiOut := newTestApp()
	app5 := NewApp(manifest)
	specA := runtime.CommandSpec{
		Group: "Items", Use: "search", Method: "POST", PathTpl: "/a/search",
		RequestBody: &runtime.RequestBody{
			MediaType: "application/json",
			Schema:    &runtime.SchemaSpec{Ref: "#/$defs/Filter"},
			Defs:      map[string]*runtime.SchemaSpec{"Filter": {Type: "object", Properties: map[string]*runtime.SchemaSpec{"a": {Type: "string"}}}},
		},
	}
	specB := runtime.CommandSpec{
		Group: "Items", Use: "search", Method: "POST", PathTpl: "/b/search",
		RequestBody: &runtime.RequestBody{
			MediaType: "application/json",
			Schema:    &runtime.SchemaSpec{Ref: "#/$defs/Filter"},
			Defs:      map[string]*runtime.SchemaSpec{"Filter": {Type: "object", Properties: map[string]*runtime.SchemaSpec{"b": {Type: "integer"}}}},
		},
	}
	testutil.NoError(t, runtime.Build(app5, "moda", []runtime.CommandSpec{specA}))
	testutil.NoError(t, runtime.Build(app5, "modb", []runtime.CommandSpec{specB}))
	app5.SetOut(multiOut)
	app5.SetErr(&bytes.Buffer{})
	app5.SetArgs([]string{"__lathe", "verify", "--json"})
	testutil.NoError(t, app5.Execute())
	testutil.Check(t, strings.Contains(multiOut.String(), `"ok": true`), "multi-module verify = %s", multiOut.String())
}
