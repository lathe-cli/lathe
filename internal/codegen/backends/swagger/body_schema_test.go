package swagger

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lathe-cli/lathe/internal/codegen/normalize"
	"github.com/lathe-cli/lathe/internal/codegen/rawir"
	"github.com/lathe-cli/lathe/internal/sourceconfig"
	"github.com/lathe-cli/lathe/internal/testutil"
	"github.com/lathe-cli/lathe/pkg/runtime"
)

func TestRequestBodyInputSemantics(t *testing.T) {
	var node schemaNode
	testutil.NoError(t, json.Unmarshal([]byte(`{"type":"object","properties":{"name":{"type":"string","x-nullable":true}}}`), &node))
	schema := convertSchema(&node)
	mod := &rawir.RawModule{Name: "demo", Operations: []rawir.RawOperation{{OperationID: "CreatePet", Method: "POST", Path: "/pets", RequestBody: &rawir.RawRequestBody{Schema: schema}}}}
	spec := normalize.Normalize(mod)[0]
	_, err := runtime.InvokeOperation(context.Background(), spec, runtime.OperationInput{HasFile: true, FileBody: []byte(`{"name":null}`)}, runtime.OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
	testutil.NoError(t, err)
	_, err = runtime.InvokeOperation(context.Background(), spec, runtime.OperationInput{HasFile: true, FileBody: []byte(`{"name":7}`)}, runtime.OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
	testutil.Require(t, err != nil, "invalid input accepted")
}

func TestRequestBodyAllOfSemantics(t *testing.T) {
	input := `{
	  "swagger": "2.0",
	  "definitions": {
	    "BaseCredential": {
	      "type": "object",
	      "required": ["name"],
	      "properties": {
	        "name": {"type": "string"}
	      }
	    },
	    "Envelope": {
	      "type": "object",
	      "properties": {
	        "errors": {"type": "array", "items": {"type": "string"}},
	        "messages": {"type": "array", "items": {"type": "string"}}
	      }
	    },
	    "SingleBody": {
	      "type": "object",
	      "properties": {
	        "label": {"type": "string"}
	      }
	    }
	  },
	  "paths": {
	    "/credentials": {
	      "post": {
	        "operationId": "Credentials_Create",
	        "parameters": [{
	          "name": "body",
	          "in": "body",
	          "required": true,
	          "schema": {
	            "allOf": [
	              {"$ref": "#/definitions/BaseCredential"},
	              {
	                "type": "object",
	                "required": ["secret"],
	                "properties": {
	                  "secret": {"type": "string", "format": "password"},
	                  "retries": {"type": "integer"}
	                }
	              }
	            ]
	          }
	        }],
	        "responses": {"200": {}}
	      },
	      "get": {
	        "operationId": "Credentials_List",
	        "parameters": [{"name": "page", "in": "query", "type": "integer"}],
	        "responses": {
	          "200": {
	            "schema": {
	              "allOf": [
	                {"$ref": "#/definitions/Envelope"},
	                {"type": "object", "properties": {"result": {"type": "array", "items": {"type": "string"}}}}
	              ]
	            }
	          }
	        }
	      }
	    },
	    "/single": {
	      "post": {
	        "operationId": "Single_Create",
	        "parameters": [{
	          "name": "body",
	          "in": "body",
	          "required": true,
	          "schema": {
	            "allOf": [{"$ref": "#/definitions/SingleBody"}]
	          }
	        }],
	        "responses": {"200": {}}
	      }
	    }
	  }
	}`
	mod := parseInput(t, input, ".json")
	specs := map[string]runtime.CommandSpec{}
	for _, spec := range normalize.Normalize(mod) {
		specs[spec.OperationID] = spec
	}

	create := specs["Credentials_Create"]
	testutil.Require(t, create.RequestBody != nil && create.RequestBody.Schema != nil, "missing request body schema")
	testutil.Require(t, len(create.RequestBody.Schema.AllOf) == 2, "allOf = %+v", create.RequestBody.Schema.AllOf)
	testutil.Require(t, create.RequestBody.Defs["BaseCredential"] != nil, "missing BaseCredential def")

	_, err := runtime.InvokeOperation(context.Background(), create, runtime.OperationInput{
		BodySets: []string{"name=svc", "secret=top-secret"},
	}, runtime.OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
	testutil.Require(t, err != nil && strings.Contains(err.Error(), "sensitive body field"), "expected sensitive --set rejection, got %v", err)

	_, err = runtime.InvokeOperation(context.Background(), create, runtime.OperationInput{
		HasFile:  true,
		FileBody: []byte(`{"name":"svc","secret":"top-secret","retries":"bad"}`),
	}, runtime.OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
	testutil.Require(t, err != nil, "invalid allOf field type accepted")

	_, err = runtime.InvokeOperation(context.Background(), create, runtime.OperationInput{
		HasFile:  true,
		FileBody: []byte(`{"secret":"top-secret"}`),
	}, runtime.OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
	testutil.Require(t, err != nil, "missing allOf required field accepted")

	res, err := runtime.InvokeOperation(context.Background(), create, runtime.OperationInput{
		HasFile:  true,
		FileBody: []byte(`{"name":"svc","secret":"top-secret","retries":3}`),
	}, runtime.OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
	testutil.NoError(t, err)
	testutil.Check(t, !strings.Contains(string(res.Data), "top-secret"), "dry-run leaked password: %s", string(res.Data))

	list := specs["Credentials_List"]
	testutil.Check(t, list.Output.ListPath == "result", "response allOf ListPath = %q, want result", list.Output.ListPath)
	testutil.Check(t, list.Output.Pagination != nil && list.Output.Pagination.Strategy == runtime.PaginationStrategyPage, "response allOf Pagination = %+v", list.Output.Pagination)

	single := specs["Single_Create"]
	params, _, err := normalize.ExpandJSONBodyFlags(single)
	testutil.NoError(t, err)
	testutil.Require(t, len(params) == 1 && params[0].Flag == "label", "single allOf body flags = %+v", params)
}

func TestParse_TopLevelProducesAndMultiFileIsolation(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"stream.json": `{
			"swagger": "2.0",
			"produces": ["text/event-stream"],
			"paths": {
				"/events-top": {"get": {"operationId": "Events_Top", "responses": {"200": {}}}},
				"/events-override": {"get": {"operationId": "Events_Override", "produces": ["application/json"], "responses": {"200": {}}}},
				"/events-cleared": {"get": {"operationId": "Events_Cleared", "produces": [], "responses": {"200": {}}}}
			}
		}`,
		"plain.json": `{
			"swagger": "2.0",
			"paths": {
				"/items": {"get": {"operationId": "Items_List", "responses": {"200": {}}}}
			}
		}`,
		"binary.yaml": `swagger: "2.0"
produces:
  - application/octet-stream
paths:
  /download:
    get:
      operationId: Files_Download
      responses:
        "200": {}
  /download-cleared:
    get:
      operationId: Files_Cleared
      produces: []
      responses:
        "200": {}
`,
	}
	names := []string{"stream.json", "plain.json", "binary.yaml"}
	for _, name := range names {
		testutil.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(files[name]), 0o644))
	}
	mod, err := Parse(&sourceconfig.Source{Name: "demo", Swagger: &sourceconfig.SwaggerConfig{Files: names}}, dir)
	testutil.NoError(t, err)
	specs := map[string]runtime.CommandSpec{}
	for _, spec := range normalize.Normalize(mod) {
		specs[spec.OperationID] = spec
	}

	top := specs["Events_Top"]
	testutil.Check(t, top.Output.ResponseMediaType == "text/event-stream", "Events_Top ResponseMediaType = %q", top.Output.ResponseMediaType)
	testutil.Check(t, top.Output.Streaming != nil && top.Output.Streaming.Strategy == "sse", "Events_Top Streaming = %+v", top.Output.Streaming)

	override := specs["Events_Override"]
	testutil.Check(t, override.Output.ResponseMediaType == "application/json" && override.Output.Streaming == nil, "Events_Override Output = %+v", override.Output)

	cleared := specs["Events_Cleared"]
	testutil.Check(t, cleared.Output.ResponseMediaType == "" && cleared.Output.Streaming == nil, "Events_Cleared Output = %+v", cleared.Output)

	plain := specs["Items_List"]
	testutil.Check(t, plain.Output.ResponseMediaType == "" && plain.Output.Streaming == nil && !plain.Output.Binary, "Items_List Output = %+v", plain.Output)

	bin := specs["Files_Download"]
	testutil.Check(t, bin.Output.ResponseMediaType == "application/octet-stream" && bin.Output.Binary, "Files_Download Output = %+v", bin.Output)

	binCleared := specs["Files_Cleared"]
	testutil.Check(t, binCleared.Output.ResponseMediaType == "" && !binCleared.Output.Binary, "Files_Cleared Output = %+v", binCleared.Output)
}

func TestParse_RejectsYAMLAliasBombsAndCycles(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{
			name: "alias-expansion",
			input: "swagger: \"2.0\"\n" +
				"x-a: &a [0, 0, 0, 0, 0]\n" +
				"x-b: &b [*a, *a, *a, *a, *a]\n" +
				"x-c: &c [*b, *b, *b, *b, *b]\n" +
				"x-d: &d [*c, *c, *c, *c, *c]\n" +
				"x-e: &e [*d, *d, *d, *d, *d]\n" +
				"x-f: [*e, *e, *e, *e, *e]\n" +
				"paths: {}\n",
			want: "budget",
		},
		{
			name: "byte-expansion",
			input: "swagger: \"2.0\"\n" +
				"x-a: &a " + strings.Repeat("x", 20000) + "\n" +
				"x-b: [" + strings.Repeat("*a,", 100) + "]\n" +
				"paths: {}\n",
			want: "budget",
		},
		{
			name:  "cyclic-alias",
			input: "swagger: \"2.0\"\nx-a: &a [*a]\npaths: {}\n",
			want:  "cyclic",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			testutil.NoError(t, os.WriteFile(filepath.Join(dir, "swagger.yaml"), []byte(tc.input), 0o644))
			_, err := Parse(&sourceconfig.Source{Name: "demo", Swagger: &sourceconfig.SwaggerConfig{Files: []string{"swagger.yaml"}}}, dir)
			testutil.Require(t, err != nil && strings.Contains(err.Error(), tc.want), "err = %v, want substring %q", err, tc.want)
		})
	}
}
