package openapi3

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/lathe-cli/lathe/internal/codegen/normalize"
	"github.com/lathe-cli/lathe/internal/codegen/rawir"
	"github.com/lathe-cli/lathe/internal/sourceconfig"
	"github.com/lathe-cli/lathe/internal/testutil"
	"github.com/lathe-cli/lathe/pkg/runtime"
)

func schemaSource(refs map[string]string) *sourceconfig.Source {
	return &sourceconfig.Source{Name: "api", Backend: sourceconfig.BackendOpenAPI3, OpenAPI3: &sourceconfig.OpenAPI3Config{
		Files: []string{"api.json"}, SchemaRefs: refs,
	}}
}

func writeDocument(t *testing.T, dir, file, data string) {
	t.Helper()
	testutil.NoError(t, os.WriteFile(filepath.Join(dir, file), []byte(data), 0o600))
}

func schemaOperation(ref string) string {
	return fmt.Sprintf(`{"paths":{"/items":{"post":{"operationId":"Create","requestBody":{"content":{"application/json":{"schema":{"$ref":%q}}}},"responses":{}}}}}`, ref)
}

func TestSchemaDocumentsOffline(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	url := server.URL + "/schema"
	transport := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = transport })
	response, err := http.Get(url)
	testutil.NoError(t, err)
	testutil.NoError(t, response.Body.Close())
	testutil.Require(t, requests.Swap(0) == 1, "direct request did not reach the counter")
	dir := t.TempDir()
	src := schemaSource(map[string]string{url: "schema.json"})
	writeDocument(t, dir, "schema.json", `{"type":"string"}`)
	for _, ref := range []string{url, url + "/other"} {
		writeDocument(t, dir, "api.json", schemaOperation(ref))
		mod, err := Parse(src, dir)
		if ref == url {
			testutil.NoError(t, err)
			body := mod.Operations[0].RequestBody.Schema
			testutil.Require(t, rawir.Resolve(body, mod.Schemas).Type == "string", "mapped schema was not loaded")
		} else if err == nil || strings.Contains(err.Error(), server.URL) {
			t.Fatal("expected a redacted unmapped reference error")
		}
		testutil.Require(t, requests.Load() == 0, "schema resolution sent an HTTP request")
	}
}

func TestMappedSchemaGraphAcrossDocuments(t *testing.T) {
	parse := func() *rawir.RawModule {
		dir := t.TempDir()
		src := schemaSource(map[string]string{
			"https://example.org/model": "model.json",
			"https://example.org/alias": "model.json",
			"https://example.org/types": "types.yaml",
		})
		src.OpenAPI3.Files = []string{"api.json", "second.json"}
		for i, file := range src.OpenAPI3.Files {
			input := fmt.Sprintf(`{
"paths":{"/%d":{"post":{"operationId":"Create%d",
"parameters":[{"name":"id","in":"query","schema":{"$ref":"https://example.org/types#/definitions/ID"}}],
"requestBody":{"content":{"application/json":{"schema":{"$ref":"https://example.org/model#"}}}},
"responses":{"200":{"content":{"application/json":{"schema":{"$ref":"https://example.org/alias#%%2Fdefinitions%%2FA~1B~0C%%20D"}}}}}}}},
"components":{"schemas":{"external_1_root":{"type":"string"},"external_1_def_A/B~C D":{"type":"integer"}}}}`, i, i)
			writeDocument(t, dir, file, input)
		}
		writeDocument(t, dir, "model.json", `{
"id":"https://example.org/model","type":"object",
"properties":{"$ref":{"type":"string"},"id":{"$ref":"https://example.org/types#/definitions/ID"}},
"patternProperties":{"^/":{"$ref":"#/definitions/A~1B~0C%20D"}},
"not":{"$ref":"#/definitions/Blocked"},
"definitions":{
"A/B~C D":{"type":"object","additionalProperties":{"$ref":"#"},"items":{"$ref":"#/definitions/A~1B~0C%20D"}},
"Blocked":{"type":"boolean"},
"Unused":{"$ref":"no.json"}
}}`)
		writeDocument(t, dir, "types.yaml", "definitions:\n  ID: {type: integer, format: int64}\n")
		mod, err := Parse(src, dir)
		testutil.NoError(t, err)
		return mod
	}
	mod := parse()
	testutil.Require(t, len(mod.Operations) == 2 && reflect.DeepEqual(mod, parse()), "schema names depend on the cache location or map order")
	for _, op := range mod.Operations {
		testutil.Require(t, op.Parameters[0].Type == "integer" && op.Parameters[0].Format == "int64", "parameter lost its schema")
		root := rawir.Resolve(op.RequestBody.Schema, mod.Schemas)
		child := root.PatternProperties["^/"]
		testutil.Require(t, child.Ref == op.Responses["200"].Schema.Ref, "alias refers to another definition")
		item := rawir.Resolve(child, mod.Schemas)
		testutil.Require(t, item.Items.Ref == child.Ref && item.AdditionalProperties.Schema.Ref == op.RequestBody.Schema.Ref, "recursive references crossed documents")
		testutil.Require(t, root.Properties["$ref"].Type == "string" && rawir.Resolve(root.Not, mod.Schemas).Type == "boolean", "lost a literal property or not target")
	}
	for _, spec := range normalize.Normalize(mod) {
		body := spec.RequestBody
		root := runtime.ResolveSchema(body.Schema, body.Defs)
		testutil.Require(t, runtime.ResolveSchema(root.Not, body.Defs).Type == "boolean" && runtime.ResolveSchema(root.PatternProperties["^/"], body.Defs).Type == "object", "compiled schema lost its targets")
	}
}

func TestMappedSchemaRecursion(t *testing.T) {
	dir := t.TempDir()
	src := schemaSource(map[string]string{"https://example.org/model": "model.json"})
	writeDocument(t, dir, "api.json", schemaOperation("https://example.org/model"))
	for _, field := range []string{"allOf", "anyOf", "oneOf", "not"} {
		child := `{"$ref":"#"}`
		if field != "not" {
			child = "[" + child + "]"
		}
		writeDocument(t, dir, "model.json", fmt.Sprintf(`{%q:%s}`, field, child))
		mod, err := Parse(src, dir)
		testutil.NoError(t, err)
		spec := normalize.Normalize(mod)[0]
		testutil.Require(t, len(spec.RequestBody.Defs) == 1, "lost recursion through %s", field)
	}
}

func TestMappedSchemaFailures(t *testing.T) {
	dir := t.TempDir()
	src := schemaSource(map[string]string{"https://example.org/model": "model.json"})
	writeDocument(t, dir, "api.json", schemaOperation("https://example.org/model"))
	for _, input := range []string{
		`{"$ref":"#"}`,
		`{"$ref":"#/definitions/A","definitions":{"A":{"$ref":"#"}}}`,
		`{"$ref":"#/definitions/Bad~2"}`,
		`{"$ref":"#/definitions/%zz"}`,
		`{"$ref":"#/definitions/Missing"}`,
		`{"$ref":"#/definitions/A","definitions":{"A":false}}`,
		`{"$ref":"#/components/schemas/A"}`,
		`{"$ref":"api.json"}`,
		`{"not":{"$ref":"https://example.org/other"}}`,
		`{"properties":{"name":{"$id":"nested"}}}`,
		`{"$ref":"#/definitions/A","definitions":{"A":{"id":"nested"}}}`,
		`{"patternProperties":{"^/":{"$ref":false}}}`,
		`{"patternProperties":{"[":{"type":"string"}}}`,
	} {
		writeDocument(t, dir, "model.json", input)
		_, err := Parse(src, dir)
		if err == nil || strings.Contains(err.Error(), "example.org") {
			t.Errorf("expected a redacted error for %s", input)
		}
	}
}

func TestSchemaDocumentsRequireExposedSchemaPositions(t *testing.T) {
	dir := t.TempDir()
	const url = "https://example.org/model"
	src := schemaSource(map[string]string{url: "model.json"})
	input := `{"paths":{"/ok":{"get":{"operationId":"OK","responses":{}}},"/bad":{"post":{"operationId":"Bad","requestBody":{"content":{"application/json":{"schema":{"$ref":"https://example.org/model"}}}}}}},"components":{"schemas":{"Unused":{"$ref":"https://example.org/model"}}}}`
	writeDocument(t, dir, "api.json", input)
	src.OpenAPI3.Expose = &sourceconfig.OpenAPIExpose{OperationIDs: []string{"OK"}}
	_, err := Parse(src, dir)
	testutil.NoError(t, err)
	src.OpenAPI3.Expose = nil
	src.LocalPath = t.TempDir()
	writeDocument(t, src.LocalPath, "model.json", "{}")
	if _, err := Parse(src, dir); err == nil {
		t.Fatal("read a mapped document outside the cache")
	}
	testutil.NoError(t, os.Symlink(filepath.Join(src.LocalPath, "model.json"), filepath.Join(dir, "model.json")))
	if _, err := Parse(src, dir); err == nil {
		t.Fatal("followed a symlink in the cache")
	}
	src.OpenAPI3.SchemaRefs[url] = "other.json"
	writeDocument(t, dir, "other.json", "{}")
	for _, item := range []string{
		`{"$ref":"https://example.org/model"}`,
		`{"get":{"parameters":[{"$ref":"https://example.org/model"}]}}`,
		`{"get":{"responses":{"200":{"$ref":"https://example.org/model"}}}}`,
		`{"post":{"requestBody":{"$ref":"https://example.org/model"}}}`,
	} {
		writeDocument(t, dir, "api.json", `{"paths":{"/items":`+item+`}}`)
		if _, err := Parse(src, dir); err == nil {
			t.Fatal("used a mapped document outside a schema position")
		}
	}
}
