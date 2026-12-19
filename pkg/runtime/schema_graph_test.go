package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lathe-cli/lathe/internal/testutil"
	"github.com/spf13/cobra"
)

func TestSensitiveBodyFieldBehindRefAndMergePath(t *testing.T) {
	defs := map[string]*SchemaSpec{
		"SecretFilter": {
			Type: "object",
			Properties: map[string]*SchemaSpec{
				"name":   {Type: "string"},
				"opaque": {Type: "string", Format: "password"},
				"nested": {Ref: "#/$defs/SecretFilter"},
			},
		},
	}
	for _, tc := range []struct {
		name string
		spec CommandSpec
	}{
		{
			name: "plain json ref",
			spec: CommandSpec{
				Group: "Items", Use: "search", Method: "POST", PathTpl: "/items/search",
				RequestBody: &RequestBody{
					Required:  true,
					MediaType: "application/json",
					Schema:    &SchemaSpec{Ref: "#/$defs/SecretFilter"},
					Defs:      defs,
				},
			},
		},
		{
			name: "templated merge path ref",
			spec: CommandSpec{
				Group: "Items", Use: "query", Method: "POST", PathTpl: "/graphql",
				RequestBody: &RequestBody{
					Required:  true,
					MediaType: "application/json",
					Template:  `{"query":"query($filter:SecretFilter){items(filter:$filter){id}}","variables":{}}`,
					MergePath: "variables",
					Schema: &SchemaSpec{
						Type:       "object",
						Properties: map[string]*SchemaSpec{"filter": {Ref: "#/$defs/SecretFilter"}},
					},
					Defs: defs,
				},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prefix := ""
			if tc.spec.RequestBody.Template != "" {
				prefix = "filter."
			}
			_, err := InvokeOperation(context.Background(), tc.spec, OperationInput{
				BodySets: []string{prefix + "nested.opaque=synthetic-secret"},
			}, OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
			testutil.Require(t, err != nil, "sensitive field behind $ref accepted by --set")
			var le *LatheError
			testutil.Require(t, errors.As(err, &le) && le.Code == CodeUsage, "err = %v, want usage error", err)

			res, err := InvokeOperation(context.Background(), tc.spec, OperationInput{
				BodySets: []string{prefix + "nested.name=safe-val"},
			}, OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
			testutil.Require(t, err == nil, "non-sensitive sibling rejected: %v", err)
			previewBytes, err := json.Marshal(res.DryRun)
			testutil.NoError(t, err)
			testutil.Check(t, bytes.Contains(previewBytes, []byte("safe-val")), "preview = %s", previewBytes)

			raw := []byte(`{"nested":{"opaque":"synthetic-secret","name":"safe-val"}}`)
			if tc.spec.RequestBody.Template != "" {
				raw = []byte(`{"filter":{"nested":{"opaque":"synthetic-secret","name":"safe-val"}}}`)
			}
			dry, err := InvokeOperation(context.Background(), tc.spec, OperationInput{
				HasFile:  true,
				FileBody: raw,
			}, OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
			testutil.Require(t, err == nil, "dry-run failed: %v", err)
			dryBytes, err := json.Marshal(dry.DryRun)
			testutil.NoError(t, err)
			testutil.Check(t, !bytes.Contains(dryBytes, []byte("synthetic-secret")), "secret leaked in dry-run: %s", dryBytes)
			testutil.Check(t, bytes.Contains(dryBytes, []byte("***")), "secret not redacted in dry-run: %s", dryBytes)
			testutil.Check(t, bytes.Contains(dryBytes, []byte("safe-val")), "non-sensitive sibling redacted in dry-run: %s", dryBytes)
		})
	}
}

func TestSensitiveArrayReferenceInComposition(t *testing.T) {
	spec := CommandSpec{
		Method: "POST", PathTpl: "/items",
		RequestBody: &RequestBody{
			MediaType: "application/json",
			Defs: map[string]*SchemaSpec{
				"Rows": {Type: "array", Items: &SchemaSpec{Type: "string"}},
			},
			Schema: &SchemaSpec{Type: "object", Properties: map[string]*SchemaSpec{
				"rows":   {AllOf: []*SchemaSpec{{Ref: SchemaDefRef("Rows"), Format: "password"}}},
				"labels": {Ref: SchemaDefRef("Rows")},
			}},
		},
	}
	opts := OperationOptions{Hostname: "https://example.invalid", DryRun: true}
	_, err := InvokeOperation(t.Context(), spec, OperationInput{BodySets: []string{"rows[0]=sample"}}, opts)
	var usage *LatheError
	testutil.Require(t, errors.As(err, &usage) && usage.Code == CodeUsage, "expected a usage error for a sensitive assignment")
	result, err := InvokeOperation(t.Context(), spec, OperationInput{
		HasFile: true, FileBody: []byte(`{"rows":["sample"],"labels":["visible"]}`),
	}, opts)
	testutil.NoError(t, err)
	body, err := json.Marshal(result.DryRun.Body)
	testutil.NoError(t, err)
	testutil.Check(t, !bytes.Contains(body, []byte("sample")), "preview exposed the sensitive array")
	testutil.Check(t, bytes.Contains(body, []byte("visible")), "preview hid a non-sensitive sibling")
}

func TestEmptyObjectReadQueryAndWaitOmission(t *testing.T) {
	readSpec := CommandSpec{
		Group: "VM", Use: "get-vms", Method: "POST", PathTpl: "/get-vms",
		Mutation: MutationRead,
		RequestBody: &RequestBody{
			Required:    true,
			EmptyObject: true,
			MediaType:   "application/json",
			Schema:      &SchemaSpec{Type: "object", Properties: map[string]*SchemaSpec{"first": {Type: "integer"}}},
		},
	}
	root := &cobra.Command{Use: "demo"}
	testutil.NoError(t, BuildFlat(root, "demo", []CommandSpec{readSpec}))
	vmCmd, _, err := root.Find([]string{"vm", "get-vms"})
	testutil.NoError(t, err)
	testutil.Check(t, vmCmd.Flags().Lookup("wait") == nil, "mutation: read POST should omit --wait")

	res, err := InvokeOperation(context.Background(), readSpec, OperationInput{}, OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
	testutil.Require(t, err == nil, "empty_object dry-run failed: %v", err)
	testutil.Require(t, res.DryRun != nil, "missing dry run result")
	bodyMap, ok := res.DryRun.Body.(map[string]any)
	testutil.Require(t, ok && len(bodyMap) == 0, "preview body = %#v, want {}", res.DryRun.Body)

	writeSpec := readSpec
	writeSpec.Mutation = MutationWrite
	bodyCopy := *readSpec.RequestBody
	bodyCopy.EmptyObject = false
	writeSpec.RequestBody = &bodyCopy
	_, err = InvokeOperation(context.Background(), writeSpec, OperationInput{}, OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
	testutil.Require(t, err != nil, "required body without EmptyObject should fail when omitted")
}

func TestTopLevelArraySetAndSchemaValidation(t *testing.T) {
	defs := map[string]*SchemaSpec{
		"VmCreate": {
			Type:     "object",
			Required: []string{"name"},
			Properties: map[string]*SchemaSpec{
				"name": {Type: "string"},
				"cpu":  {Type: "integer"},
			},
		},
	}
	spec := CommandSpec{
		Group: "VM", Use: "create-vm", Method: "POST", PathTpl: "/create-vm",
		RequestBody: &RequestBody{
			Required:  true,
			MediaType: "application/json",
			Schema:    &SchemaSpec{Type: "array", Items: &SchemaSpec{Ref: "#/$defs/VmCreate"}},
			Defs:      defs,
		},
	}
	res, err := InvokeOperation(context.Background(), spec, OperationInput{
		BodySets:       []string{"[0].cpu=4"},
		BodyStringSets: []string{"[0].name=vm-01"},
	}, OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
	testutil.Require(t, err == nil, "top-level array --set failed: %v", err)
	arr, ok := res.DryRun.Body.([]any)
	testutil.Require(t, ok && len(arr) == 1, "preview body = %#v, want 1-element array", res.DryRun.Body)
	item, _ := arr[0].(map[string]any)
	testutil.Check(t, item["name"] == "vm-01" && item["cpu"] == json.Number("4"), "item = %#v", item)

	_, err = InvokeOperation(context.Background(), spec, OperationInput{
		BodySets: []string{"[0].cpu=4"},
	}, OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
	testutil.Require(t, err != nil && strings.Contains(err.Error(), "#/0/name"), "err = %v, want missing #/0/name", err)
}

func TestGraphQLEnvelopeRejectsFileAndFlagConflicts(t *testing.T) {
	spec := CommandSpec{
		Group: "Apps", Use: "list", Method: "POST", PathTpl: "/graphql",
		Params: []ParamSpec{
			{Name: "filter.name", Flag: "filter-name", In: InVariable, GoType: "string"},
		},
		RequestBody: &RequestBody{
			Required:  true,
			MediaType: "application/json",
			Template:  `{"query":"query($filter:Filter){apps(filter:$filter){id}}","variables":{}}`,
			MergePath: "variables",
		},
	}
	_, err := InvokeOperation(context.Background(), spec, OperationInput{
		HasFile:  true,
		FileBody: []byte(`{"filter":{"name":"a"}}`),
		Values:   map[string]any{"variable:filter.name": "b"},
		Changed:  map[string]bool{"variable:filter.name": true},
	}, OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
	testutil.Require(t, err != nil, "expected conflict between --file and variable flag")

	_, err = InvokeOperation(context.Background(), spec, OperationInput{
		BodySets: []string{"filter.name=a"},
		Values:   map[string]any{"variable:filter.name": "b"},
		Changed:  map[string]bool{"variable:filter.name": true},
	}, OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
	testutil.Require(t, err != nil, "expected conflict between variable flag and --set")
}

func TestErrorPathAndResultPathExecution(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/err":
			_, _ = w.Write([]byte(`{"data":null,"errors":[{"message":"permission denied"}]}`))
		case "/paged":
			if calls == 1 {
				_, _ = w.Write([]byte(`{"data":{"apps":{"nodes":[{"id":"1"}],"pageInfo":{"endCursor":"c1"}}}}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":null,"errors":[{"message":"page 2 boom"}]}`))
		case "/single":
			_, _ = w.Write([]byte(`{"data":{"app":{"id":"a1","name":"demo","status":"READY"}}}`))
		}
	}))
	defer srv.Close()

	errSpec := CommandSpec{
		Group: "Apps", Use: "fail", Method: "POST", PathTpl: "/err",
		Output: OutputHints{ErrorPath: "errors"},
	}
	_, err := InvokeOperation(context.Background(), errSpec, OperationInput{}, OperationOptions{Hostname: srv.URL})
	var le *LatheError
	testutil.Require(t, errors.As(err, &le) && le.Code == CodeAPIError && le.ExitCode == ExitAPIError && strings.Contains(le.Detail, "permission denied"), "err = %#v", err)

	calls = 0
	pagedSpec := CommandSpec{
		Group: "Apps", Use: "list", Method: "POST", PathTpl: "/paged",
		RequestBody: &RequestBody{MediaType: "application/json", Template: `{"query":"q","variables":{}}`, MergePath: "variables"},
		Output: OutputHints{
			ListPath:  "data.apps.nodes",
			ErrorPath: "errors",
			Pagination: &PaginationHint{
				Strategy:   "body-cursor",
				TokenParam: "variables.after",
				TokenField: "data.apps.pageInfo.endCursor",
			},
		},
	}
	_, err = InvokeOperation(context.Background(), pagedSpec, OperationInput{}, OperationOptions{Hostname: srv.URL, PaginateAll: true, MaxPages: 5})
	testutil.Require(t, errors.As(err, &le) && le.Code == CodeAPIError && strings.Contains(le.Detail, "page 2 boom"), "paged err = %#v", err)

	singleSpec := CommandSpec{
		Group: "Apps", Use: "get", Method: "POST", PathTpl: "/single",
		Output: OutputHints{
			ResultPath:     "data.app",
			DefaultColumns: []string{"id", "name", "status"},
		},
	}
	res, err := InvokeOperation(context.Background(), singleSpec, OperationInput{}, OperationOptions{Hostname: srv.URL})
	testutil.NoError(t, err)
	var buf bytes.Buffer
	testutil.NoError(t, renderTable(res.Data, &buf, singleSpec.Output))
	out := buf.String()
	testutil.Check(t, strings.Contains(out, "ID") && strings.Contains(out, "a1") && strings.Contains(out, "demo") && strings.Contains(out, "READY"), "table = %s", out)
}

func TestScaledNumberNumberAndArrayTableFormatting(t *testing.T) {
	bytesFmt, ok := ColumnFormatPreset("bytes")
	testutil.Require(t, ok, "bytes preset missing")
	decBytesFmt, ok := ColumnFormatPreset("decimal_bytes")
	testutil.Require(t, ok, "decimal_bytes preset missing")
	hzFmt, ok := ColumnFormatPreset("hz")
	testutil.Require(t, ok, "hz preset missing")
	bytesIntFmt := bytesFmt
	bytesIntFmt.MaxFractionDigits = 0

	rows := []byte(`[{"name":"vm-1","mem":2155872256000,"disk":1500000000,"freq":2600000000,"zero":0,"usage":98.5,"tags":["prod","db"],"cluster":{"name":"c1"}}]`)
	outHints := OutputHints{
		DefaultColumns: []string{"name", "mem", "disk", "freq", "zero", "usage", "tags", "cluster.name"},
		ColumnFormats: map[string]ColumnFormat{
			"mem":   bytesFmt,
			"disk":  decBytesFmt,
			"freq":  hzFmt,
			"zero":  bytesIntFmt,
			"usage": {Kind: "number", Grouping: true, MaxFractionDigits: 1, Unit: "%"},
		},
	}
	var buf bytes.Buffer
	testutil.NoError(t, renderTable(rows, &buf, outHints))
	got := buf.String()
	for _, want := range []string{"1.96 TiB", "1.5 GB", "2.6 GHz", "0 B", "98.5 %", "prod, db", "c1"} {
		testutil.Check(t, strings.Contains(got, want), "table missing %q:\n%s", want, got)
	}
}

func TestCatalogBodyPathAndSharedDefs(t *testing.T) {
	defs := map[string]*SchemaSpec{
		"VmWhereInput": {
			Type: "object",
			Properties: map[string]*SchemaSpec{
				"name":    {Type: "string", Nullable: true},
				"cluster": {Ref: "#/$defs/ClusterWhereInput", Nullable: true},
				"AND":     {Type: "array", Items: &SchemaSpec{Ref: "#/$defs/VmWhereInput"}},
			},
		},
		"ClusterWhereInput": {
			Type: "object",
			Properties: map[string]*SchemaSpec{
				"id":   {Type: "string"},
				"name": {Type: "string"},
				"vms":  {Ref: "#/$defs/VmWhereInput"},
			},
		},
	}
	spec := CommandSpec{
		Group: "VM", Use: "get-vms", Method: "POST", PathTpl: "/get-vms",
		Mutation: MutationRead,
		RequestBody: &RequestBody{
			Required:    true,
			EmptyObject: true,
			MediaType:   "application/json",
			Schema: &SchemaSpec{
				Type: "object",
				Properties: map[string]*SchemaSpec{
					"where": {Ref: "#/$defs/VmWhereInput"},
				},
			},
			Defs: defs,
		},
	}
	root := &cobra.Command{Use: "occtl"}
	testutil.NoError(t, BuildFlat(root, "occtl", []CommandSpec{spec}))

	opts := CatalogOptions{CLIName: "occtl"}
	cat := BuildCatalog(root, opts)
	testutil.Require(t, cat.CatalogSchemaVersion == CatalogSchemaVersion && len(cat.Defs) == 2, "catalog = %+v", cat)

	detail, ok := FindCatalogCommand(root, []string{"vm", "get-vms"}, opts)
	testutil.Require(t, ok && detail.Body != nil && detail.Body.Schema != nil && len(detail.Body.Schema.Defs) == 2, "detail = %+v", detail)

	bp, found, err := FindCatalogBodyPath(root, []string{"vm", "get-vms"}, "where.cluster", opts)
	testutil.Require(t, err == nil && found, "FindCatalogBodyPath: found=%v err=%v", found, err)
	testutil.Require(t, bp.Ref == "ClusterWhereInput" && len(bp.Fields) == 3, "bp = %+v", bp)

	_, _, err = FindCatalogBodyPath(root, []string{"vm", "get-vms"}, "where.missing", opts)
	testutil.Require(t, err != nil, "expected error for missing body path")
}

func TestSecurityHardening_NestedArrayRedactionErrorPathAndBodyPathSensitivity(t *testing.T) {
	nestedSpec := CommandSpec{
		Group: "Auth", Use: "rotate", Method: "POST", PathTpl: "/rotate",
		RequestBody: &RequestBody{
			Required:  true,
			MediaType: "application/json",
			Schema: &SchemaSpec{
				Type: "object",
				Properties: map[string]*SchemaSpec{
					"auth": {
						Type: "object",
						Properties: map[string]*SchemaSpec{
							"pins": {Type: "array", Items: &SchemaSpec{Type: "array", Items: &SchemaSpec{Type: "string", Format: "password"}}},
						},
					},
				},
			},
		},
	}
	dry, err := InvokeOperation(context.Background(), nestedSpec, OperationInput{
		HasFile:  true,
		FileBody: []byte(`{"auth":{"pins":[["synthetic-pin-99"]]}}`),
	}, OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
	testutil.Require(t, err == nil, "dry-run failed: %v", err)
	dryBytes, err := json.Marshal(dry.DryRun)
	testutil.NoError(t, err)
	testutil.Check(t, !bytes.Contains(dryBytes, []byte("synthetic-pin-99")) && bytes.Contains(dryBytes, []byte("***")), "2D password array leaked: %s", dryBytes)

	testutil.Check(t, sensitivePreset(nestedSpec.RequestBody.Schema, nil, map[string]any{
		"auth": map[string]any{"pins": []any{[]any{"synthetic-pin-99"}}},
	}, nil), "2D password array preset must be flagged sensitive")

	arrMergeSpec := CommandSpec{
		Group: "Auth", Use: "batch", Method: "POST", PathTpl: "/graphql",
		RequestBody: &RequestBody{
			Required:  true,
			MediaType: "application/json",
			Template:  `{"query":"m","variables":[]}`,
			MergePath: "variables",
			Schema: &SchemaSpec{
				Type: "array",
				Items: &SchemaSpec{
					Type:       "object",
					Properties: map[string]*SchemaSpec{"opaque": {Type: "string", Format: "password"}},
				},
			},
		},
	}
	dryArr, err := InvokeOperation(context.Background(), arrMergeSpec, OperationInput{
		HasFile:  true,
		FileBody: []byte(`[{"opaque":"synthetic-batch-secret"}]`),
	}, OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
	testutil.Require(t, err == nil, "array merge dry-run failed: %v", err)
	dryArrBytes, err := json.Marshal(dryArr.DryRun)
	testutil.NoError(t, err)
	testutil.Check(t, !bytes.Contains(dryArrBytes, []byte("synthetic-batch-secret")) && bytes.Contains(dryArrBytes, []byte("***")), "array merge secret leaked: %s", dryArrBytes)

	const secretToken = "synthetic-bearer-token-xyz"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":null,"errors":[{"message":"unauthorized token ` + secretToken + `"}]}`))
	}))
	defer srv.Close()
	errSpec := CommandSpec{
		Group: "Apps", Use: "fail", Method: "POST", PathTpl: "/graphql",
		Output: OutputHints{ErrorPath: "errors"},
	}
	_, err = InvokeOperation(context.Background(), errSpec, OperationInput{}, OperationOptions{
		Hostname: srv.URL,
		Client:   ClientOptions{Auth: BearerAuth{Token: secretToken}},
	})
	var le *LatheError
	testutil.Require(t, errors.As(err, &le) && le.Code == CodeAPIError, "err = %#v", err)
	testutil.Check(t, !strings.Contains(le.Detail, secretToken) && strings.Contains(le.Detail, "***"), "credential leaked in error_path detail: %q", le.Detail)

	arrBodySpec := CommandSpec{
		Group: "Items", Use: "create", Method: "POST", PathTpl: "/items",
		RequestBody: &RequestBody{
			Required:  true,
			MediaType: "application/json",
			Schema: &SchemaSpec{
				Type: "object",
				Properties: map[string]*SchemaSpec{
					"items": {
						Type: "array",
						Items: &SchemaSpec{
							Type: "object",
							Properties: map[string]*SchemaSpec{
								"auth": {
									Type:       "object",
									Properties: map[string]*SchemaSpec{"opaque": {Type: "string", Format: "password"}},
								},
							},
						},
					},
				},
			},
		},
	}
	root := &cobra.Command{Use: "demo"}
	testutil.NoError(t, BuildFlat(root, "demo", []CommandSpec{arrBodySpec}))
	bp, found, err := FindCatalogBodyPath(root, []string{"items", "create"}, "items.auth", CatalogOptions{CLIName: "demo"})
	testutil.Require(t, err == nil && found && len(bp.Fields) == 1, "bp = %+v err=%v", bp, err)
	testutil.Check(t, bp.Fields[0].Sensitive && bp.Fields[0].Setter == "--file <path>", "array-omitted body-path field = %+v", bp.Fields[0])
}
