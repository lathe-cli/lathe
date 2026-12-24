package runtime

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestBodySetRejectsTopLevelArrayConflictOnObjectBodies(t *testing.T) {
	bodyParam := ParamSpec{
		Name:   "name",
		Flag:   "name",
		In:     InBody,
		GoType: "string",
	}
	nameVal := "alice"

	cases := []struct {
		name  string
		spec  CommandSpec
		input func(sets, stringSets []string) OperationInput
	}{
		{
			name: "preset with nil schema",
			spec: CommandSpec{
				Method:  "POST",
				PathTpl: "/items",
				RequestBody: &RequestBody{
					MediaType: "application/json",
					Preset:    json.RawMessage(`{"kind":"demo"}`),
				},
			},
			input: func(sets, stringSets []string) OperationInput {
				return OperationInput{BodySets: sets, BodyStringSets: stringSets}
			},
		},
		{
			name: "preset with runtime schema",
			spec: CommandSpec{
				Method:  "POST",
				PathTpl: "/items",
				RequestBody: &RequestBody{
					MediaType:     "application/json",
					Preset:        json.RawMessage(`{"kind":"demo"}`),
					Schema:        &SchemaSpec{Type: "object", Properties: map[string]*SchemaSpec{"kind": {Type: "string"}}},
					RuntimeSchema: &RuntimeSchemaSpec{ResponsePath: "schema"},
				},
			},
			input: func(sets, stringSets []string) OperationInput {
				return OperationInput{BodySets: sets, BodyStringSets: stringSets}
			},
		},
		{
			name: "in-body param without flag and nil schema",
			spec: CommandSpec{
				Method:  "POST",
				PathTpl: "/items",
				Params:  []ParamSpec{bodyParam},
				RequestBody: &RequestBody{
					MediaType: "application/json",
				},
			},
			input: func(sets, stringSets []string) OperationInput {
				return OperationInput{BodySets: sets, BodyStringSets: stringSets}
			},
		},
		{
			name: "in-body param with flag and nil schema",
			spec: CommandSpec{
				Method:  "POST",
				PathTpl: "/items",
				Params:  []ParamSpec{bodyParam},
				RequestBody: &RequestBody{
					MediaType: "application/json",
				},
			},
			input: func(sets, stringSets []string) OperationInput {
				return OperationInput{
					Values:         map[string]any{boundParamKey(bodyParam): &nameVal},
					Changed:        map[string]bool{boundParamKey(bodyParam): true},
					BodySets:       sets,
					BodyStringSets: stringSets,
				}
			},
		},
		{
			name: "in-body param with runtime schema",
			spec: CommandSpec{
				Method:  "POST",
				PathTpl: "/items",
				Params:  []ParamSpec{bodyParam},
				RequestBody: &RequestBody{
					MediaType:     "application/json",
					Schema:        &SchemaSpec{Type: "object", Properties: map[string]*SchemaSpec{"name": {Type: "string"}}},
					RuntimeSchema: &RuntimeSchemaSpec{ResponsePath: "schema"},
				},
			},
			input: func(sets, stringSets []string) OperationInput {
				return OperationInput{BodySets: sets, BodyStringSets: stringSets}
			},
		},
		{
			name: "empty object with nil schema",
			spec: CommandSpec{
				Method:  "POST",
				PathTpl: "/items",
				RequestBody: &RequestBody{
					MediaType:   "application/json",
					EmptyObject: true,
				},
			},
			input: func(sets, stringSets []string) OperationInput {
				return OperationInput{BodySets: sets, BodyStringSets: stringSets}
			},
		},
		{
			name: "empty object with runtime schema",
			spec: CommandSpec{
				Method:  "POST",
				PathTpl: "/items",
				RequestBody: &RequestBody{
					MediaType:     "application/json",
					EmptyObject:   true,
					Schema:        &SchemaSpec{Type: "object"},
					RuntimeSchema: &RuntimeSchemaSpec{ResponsePath: "schema"},
				},
			},
			input: func(sets, stringSets []string) OperationInput {
				return OperationInput{BodySets: sets, BodyStringSets: stringSets}
			},
		},
		{
			name: "empty object with runtime schema and nil static schema",
			spec: CommandSpec{
				Method:  "POST",
				PathTpl: "/items",
				RequestBody: &RequestBody{
					MediaType:     "application/json",
					EmptyObject:   true,
					RuntimeSchema: &RuntimeSchemaSpec{ResponsePath: "schema"},
				},
			},
			input: func(sets, stringSets []string) OperationInput {
				return OperationInput{BodySets: sets, BodyStringSets: stringSets}
			},
		},
		{
			name: "open object schema without preset or flags",
			spec: CommandSpec{
				Method:  "POST",
				PathTpl: "/items",
				RequestBody: &RequestBody{
					MediaType: "application/json",
					Schema:    &SchemaSpec{Type: "object", AdditionalProperties: &AdditionalPropertiesSpec{Allowed: true}},
				},
			},
			input: func(sets, stringSets []string) OperationInput {
				return OperationInput{BodySets: sets, BodyStringSets: stringSets}
			},
		},
		{
			name: "envelope template with merge path and nil schema",
			spec: CommandSpec{
				Method:  "POST",
				PathTpl: "/graphql",
				RequestBody: &RequestBody{
					MediaType: "application/json",
					Template:  `{"query":"mutation{run}","variables":{}}`,
					MergePath: "variables",
				},
			},
			input: func(sets, stringSets []string) OperationInput {
				return OperationInput{BodySets: sets, BodyStringSets: stringSets}
			},
		},
		{
			name: "envelope template with empty merge path and nil schema",
			spec: CommandSpec{
				Method:  "POST",
				PathTpl: "/rpc",
				RequestBody: &RequestBody{
					MediaType: "application/json",
					Template:  `{"action":"run"}`,
				},
			},
			input: func(sets, stringSets []string) OperationInput {
				return OperationInput{BodySets: sets, BodyStringSets: stringSets}
			},
		},
	}

	assignments := []struct {
		name       string
		sets       []string
		stringSets []string
	}{
		{name: "set-nested-array-index", sets: []string{"[0].foo=bar"}},
		{name: "set-str-nested-array-index", stringSets: []string{"[0].foo=bar"}},
		{name: "set-root-array-index", sets: []string{"[0]=bar"}},
		{name: "set-str-root-array-index", stringSets: []string{"[0]=bar"}},
		{name: "set-nested-empty-key-array-index", sets: []string{"items.[0].foo=bar"}},
		{name: "set-str-nested-empty-key-array-index", stringSets: []string{"items.[0].foo=bar"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, assign := range assignments {
				t.Run(assign.name, func(t *testing.T) {
					hits := 0
					server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						hits++
						w.WriteHeader(http.StatusOK)
						_, _ = w.Write([]byte(`{}`))
					}))
					defer server.Close()

					_, err := InvokeOperation(t.Context(), tc.spec, tc.input(assign.sets, assign.stringSets), OperationOptions{
						Hostname: server.URL,
					})
					if err == nil {
						t.Fatalf("expected usage error for %s, got nil (hits=%d)", assign.name, hits)
					}
					if hits != 0 {
						t.Fatalf("invalid body input sent %d HTTP requests", hits)
					}
					var le *LatheError
					var detailErr *usageDetailError
					if errors.As(err, &le) {
						if le.Code != CodeUsage {
							t.Fatalf("error code = %q, want %q (err=%v)", le.Code, CodeUsage, err)
						}
					} else if !errors.As(err, &detailErr) {
						t.Fatalf("expected usage error, got %T (%v)", err, err)
					}
				})
			}
		})
	}
}

func TestBodySetStillAllowsValidObjectAndTopLevelArrayPaths(t *testing.T) {
	t.Run("empty object allows object fields", func(t *testing.T) {
		spec := CommandSpec{
			Method:  "POST",
			PathTpl: "/items",
			RequestBody: &RequestBody{
				MediaType:   "application/json",
				EmptyObject: true,
			},
		}
		res, err := InvokeOperation(t.Context(), spec, OperationInput{
			BodySets:       []string{"items[0].count=2"},
			BodyStringSets: []string{"items[0].name=alpha"},
		}, OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		raw, err := json.Marshal(res.DryRun.Body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		if string(raw) != `{"items":[{"count":2,"name":"alpha"}]}` {
			t.Fatalf("body = %s", raw)
		}
	})

	t.Run("schemaless body without object markers allows top-level array", func(t *testing.T) {
		spec := CommandSpec{
			Method:  "POST",
			PathTpl: "/items",
			RequestBody: &RequestBody{
				MediaType: "application/json",
			},
		}
		res, err := InvokeOperation(t.Context(), spec, OperationInput{
			BodySets:       []string{"[0].count=2"},
			BodyStringSets: []string{"[0].name=alpha"},
		}, OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		raw, err := json.Marshal(res.DryRun.Body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		if string(raw) != `[{"count":2,"name":"alpha"}]` {
			t.Fatalf("body = %s", raw)
		}
	})

	t.Run("schemaless body rejects nested empty-key array segment", func(t *testing.T) {
		for _, assignment := range []string{"items.[0].foo=bar", "[0].[1]=bar"} {
			if _, err := buildBodyFromSet([]string{assignment}, nil); err == nil {
				t.Fatalf("expected error for %q", assignment)
			}
		}
	})

	t.Run("open object schema rejects root and nested array index paths in path validation", func(t *testing.T) {
		spec := CommandSpec{
			Method:  "POST",
			PathTpl: "/items",
			RequestBody: &RequestBody{
				MediaType: "application/json",
				Schema: &SchemaSpec{
					Type:                 "object",
					AdditionalProperties: &AdditionalPropertiesSpec{Allowed: true},
					Properties: map[string]*SchemaSpec{
						"meta": {Type: "object"},
					},
				},
			},
		}
		if err := validateSetBodyPaths(spec, []string{"[0].foo=bar"}, nil); err == nil {
			t.Fatal("expected validateSetBodyPaths to reject [0].foo on open object schema")
		}
		if err := validateSetBodyPaths(spec, nil, []string{"meta[0]=bar"}); err == nil {
			t.Fatal("expected validateSetBodyPaths to reject meta[0] on object property")
		}
		if err := validateSetBodyPaths(spec, []string{"meta.any=ok"}, nil); err != nil {
			t.Fatalf("unexpected error for object property path: %v", err)
		}
	})
}

func TestBuild_BodySetRejectsTopLevelArrayConflictOnObjectBodies(t *testing.T) {
	specs := []struct {
		name string
		spec CommandSpec
	}{
		{
			name: "preset",
			spec: CommandSpec{
				Group: "Items", Use: "create", Method: "POST", PathTpl: "/items",
				Security: &SecurityHint{Public: true},
				RequestBody: &RequestBody{
					MediaType: "application/json",
					Preset:    json.RawMessage(`{"kind":"demo"}`),
				},
			},
		},
		{
			name: "in-body-param",
			spec: CommandSpec{
				Group: "Items", Use: "create", Method: "POST", PathTpl: "/items",
				Security: &SecurityHint{Public: true},
				Params:   []ParamSpec{{Name: "name", Flag: "name", In: InBody, GoType: "string"}},
				RequestBody: &RequestBody{
					MediaType: "application/json",
				},
			},
		},
		{
			name: "empty-object",
			spec: CommandSpec{
				Group: "Items", Use: "create", Method: "POST", PathTpl: "/items",
				Security: &SecurityHint{Public: true},
				RequestBody: &RequestBody{
					MediaType:   "application/json",
					EmptyObject: true,
				},
			},
		},
	}

	for _, tc := range specs {
		t.Run(tc.name, func(t *testing.T) {
			for _, flag := range []string{"--set", "--set-str"} {
				t.Run(flag, func(t *testing.T) {
					isolateRuntime(t)
					root, host, recorded := newRecordingRoot(t, tc.spec)
					root.SetArgs([]string{"demo", "items", "create", "--hostname", host, flag, "[0].foo=bar"})
					err := root.Execute()
					if err == nil || ClassifyError(err).Code != CodeUsage {
						t.Fatalf("expected usage error, got %v", err)
					}
					body, _ := recorded()
					if len(body) != 0 {
						t.Fatalf("invalid body input sent request: %s", body)
					}
				})
			}
		})
	}
}
