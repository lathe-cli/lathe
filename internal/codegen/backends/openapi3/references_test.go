package openapi3

import (
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/lathe-cli/lathe/internal/sourceconfig"
)

func TestComponentReferencesMatchInline(t *testing.T) {
	body := `{"required":true,"content":{"application/json":{"schema":{"type":"object","properties":{"value":{"type":"string"}}}}}}`
	response := `{"content":{"application/json":{"schema":{"type":"array","items":{"type":"string"}}}}}`
	input := `{"paths":{"/items":{"post":{"operationId":"Create","requestBody":%s,"responses":{"200":%s}}}},"components":{"requestBodies":{"Alias":{"$ref":"#/components/requestBodies/A~1B~0C"},"A/B~C":%s},"responses":{"Alias":{"$ref":"#/components/responses/A~1B~0C"},"A/B~C":%s}}}`
	want, err := parseInput(t, fmt.Sprintf(input, body, response, body, response), ".json", nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := parseInput(t, fmt.Sprintf(input, `{"$ref":"#/components/requestBodies/Alias"}`, `{"$ref":"#/components/responses/Alias"}`, body, response), ".json", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("referenced operation = %+v, inline = %+v", got.Operations, want.Operations)
	}
}

func TestComponentReferenceFailuresAndExposure(t *testing.T) {
	for _, kind := range []string{"requestBodies", "responses", "pathItems"} {
		for _, tc := range []struct{ name, ref, target string }{
			{"missing", "#/components/" + kind + "/Missing", `{}`},
			{"null", "#/components/" + kind + "/Value", `null`},
			{"scalar", "#/components/" + kind + "/Value", `false`},
			{"wrong-object", "#/components/" + kind + "/Value", `{"type":"string"}`},
			{"cycle", "#/components/" + kind + "/Value", `{"$ref":"#/components/` + kind + `/Value"}`},
			{"external", "https://example.invalid/spec.json", `{}`},
			{"file", "other.yaml#/components/" + kind + "/Value", `{}`},
			{"wrong-component", "#/components/schemas/Value", `{}`},
			{"bad-escape", "#/components/" + kind + "/A~2B", `{}`},
		} {
			t.Run(kind+"/"+tc.name, func(t *testing.T) {
				op := `"get":{"operationId":"Broken","requestBody":{"$ref":%q},"responses":{}}`
				if kind == "responses" {
					op = `"get":{"operationId":"Broken","responses":{"200":{"$ref":%q}}}`
				}
				item := fmt.Sprintf(`{`+op+`}`, tc.ref)
				if kind == "pathItems" {
					item = fmt.Sprintf(`{"$ref":%q,"get":{"operationId":"Broken","responses":{}}}`, tc.ref)
				}
				input := fmt.Sprintf(`{"paths":{"/broken":%s,"/ok":{"get":{"operationId":"OK","responses":{}}}},"components":{%q:{"Value":%s}}}`, item, kind, tc.target)
				if _, err := parseInput(t, input, ".json", nil); err == nil {
					t.Fatal("invalid reference accepted")
				}
				mod, err := parseInput(t, input, ".json", &sourceconfig.OpenAPIExpose{OperationIDs: []string{"OK"}})
				if err != nil || len(mod.Operations) != 1 || mod.Operations[0].OperationID != "OK" {
					t.Fatalf("unexposed reference: module=%+v error=%v", mod, err)
				}
			})
		}
	}
}

func TestPathItemReferencesAndOverrides(t *testing.T) {
	input := `{"servers":[{"url":"/root"}],"paths":{
"/a":{"$ref":"#/components/pathItems/Alias","servers":[{"url":"/inline"}],"get":{"operationId":"Inline","parameters":[{"name":"region","in":"query","schema":{"type":"integer"}}],"servers":[{"url":"/operation"}],"responses":{}}},
"/b":{"$ref":"#/components/pathItems/Alias"}},
"components":{"pathItems":{"Alias":{"$ref":"#/components/pathItems/A~1B~0C"},"A/B~C":{"servers":[{"url":"/component"}],"parameters":[{"name":"region","in":"query","schema":{"type":"string"}}],"get":{"operationId":"Shared","responses":{}},"post":{"operationId":"Create","responses":{}}}}}}`
	mod, err := parseInput(t, input, ".json", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(mod.Operations) != 4 {
		t.Fatalf("operations = %+v", mod.Operations)
	}
	for _, op := range mod.Operations {
		wantBase, wantType := "/component", "string"
		if op.Path == "/a" {
			wantBase = "/inline"
			if op.OperationID == "Inline" {
				wantBase, wantType = "/operation", "integer"
			}
		}
		if op.ServerBasePath != wantBase || len(op.Parameters) != 1 || op.Parameters[0].Type != wantType {
			t.Fatalf("%s %s: base=%s parameters=%+v", op.Method, op.Path, op.ServerBasePath, op.Parameters)
		}
	}
	selected, err := parseInput(t, input, ".json", &sourceconfig.OpenAPIExpose{OperationIDs: []string{"Shared"}})
	if err != nil || len(selected.Operations) != 1 || selected.Operations[0].Path != "/b" {
		t.Fatalf("selection after resolution: %+v, %v", selected, err)
	}
}

func TestYAML12StringsAndBooleans(t *testing.T) {
	input := `paths:
  /values:
    post:
      operationId: NO
      parameters:
        - name: off
          in: query
          required: true
          schema:
            type: string
            default: NO
            enum: [NO, no, No, off, OFF, on, ON, yes, YES, y, n, 12:34, true, false]
      requestBody:
        required: false
        content:
          application/json:
            schema:
              type: object
              properties:
                off: {type: string}
                NO: {type: boolean, default: true}
      responses: {200: {}}
`
	mod, err := parseInput(t, input, ".yaml", nil)
	if err != nil {
		t.Fatal(err)
	}
	op := mod.Operations[0]
	want := []string{"NO", "no", "No", "off", "OFF", "on", "ON", "yes", "YES", "y", "n", "12:34", "true", "false"}
	if op.OperationID != "NO" || op.Parameters[0].Name != "off" || op.Parameters[0].Default != "NO" || !op.Parameters[0].Required || !reflect.DeepEqual(op.Parameters[0].Enum, want) || op.RequestBody.Required || op.RequestBody.Schema.Properties["off"] == nil || op.RequestBody.Schema.Properties["NO"] == nil {
		t.Fatalf("YAML values changed: %+v", op)
	}
	for _, token := range []string{"off", "on", "yes", "no", "NO", "y", "n"} {
		bad := strings.Replace(input, "required: true", "required: "+token, 1)
		if _, err := parseInput(t, bad, ".yaml", nil); err == nil {
			t.Fatalf("YAML 1.1 boolean %q accepted", token)
		}
	}
}

func TestBatchedReferenceAndStructuralDiagnostics(t *testing.T) {
	input := `paths:
  /a:
    post:
      operationId: Create
      parameters:
        - name: bad
          in: invalid
        - name: enabled
          in: query
          required: off
      requestBody:
        $ref: '#/components/requestBodies/Missing'
      responses:
        '200':
          $ref: '#/components/responses/Missing'
  /b:
    get:
      operationId: List
      responses:
        '200':
          $ref: other.yaml
`
	_, err := parseInput(t, input, ".yaml", nil)
	if err == nil {
		t.Fatal("invalid document accepted")
	}
	message := err.Error()
	for _, position := range []string{":7:15:", ":10:21:", ":12:15:", ":15:17:", ":21:17:"} {
		if !strings.Contains(message, position) {
			t.Fatalf("missing position %s in %s", position, message)
		}
	}
}

func TestReferenceSiblingsDoNotReplaceContent(t *testing.T) {
	input := `{"paths":{"/items":{"post":{"operationId":"Create","requestBody":{"$ref":"#/components/requestBodies/Body","required":false,"content":{"text/plain":{}}},"responses":{"200":{"$ref":"#/components/responses/Result","content":{"text/plain":{}}}}}}},"components":{"requestBodies":{"Body":{"required":true,"content":{"application/json":{"schema":{"type":"string"}}}}},"responses":{"Result":{"content":{"application/json":{"schema":{"type":"integer"}}}}}}}`
	mod, err := parseInput(t, input, ".json", nil)
	if err != nil {
		t.Fatal(err)
	}
	op := mod.Operations[0]
	if !op.RequestBody.Required || op.RequestBody.MediaType != "application/json" || op.Responses["200"].MediaType != "application/json" || op.Responses["200"].Schema.Type != "integer" {
		t.Fatalf("reference siblings replaced content: %+v", op)
	}
}

func TestJSONBatchedDiagnostics(t *testing.T) {
	input := `{
  "paths": {
    "/a": {
      "get": {
        "operationId": "List",
        "parameters": [
          {"name":"first","in":"query","required":"off"},
          {"name":"second","in":"invalid"}
        ],
        "responses": {"200":{"$ref":"#/components/responses/Missing"}}
      }
    }
  }
}`
	_, err := parseInput(t, input, ".json", nil)
	if err == nil {
		t.Fatal("invalid document accepted")
	}
	message := err.Error()
	for _, position := range []string{":7:51:", ":8:33:", ":10:37:"} {
		if !strings.Contains(message, position) {
			t.Fatalf("missing position %s in %s", position, message)
		}
	}
}

func TestExternalReferenceDiagnosticsDoNotExposeCredentials(t *testing.T) {
	marker := "[已隐藏]"
	refURL := &url.URL{Scheme: "https", Host: "example.invalid", User: url.UserPassword(marker, marker), Path: "/spec", RawQuery: url.Values{"token": {marker}}.Encode()}
	for _, kind := range []string{"parameters", "requestBodies", "responses", "pathItems", "schemas"} {
		ref := refURL.String()
		value := fmt.Sprintf(`{"$ref":%q}`, ref)
		op := `"get":{"operationId":"List","responses":{}}`
		switch kind {
		case "parameters":
			op = `"get":{"operationId":"List","parameters":[` + value + `],"responses":{}}`
		case "requestBodies":
			op = `"get":{"operationId":"List","requestBody":` + value + `,"responses":{}}`
		case "responses":
			op = `"get":{"operationId":"List","responses":{"200":` + value + `}}`
		case "pathItems":
			op = `"$ref":` + fmt.Sprintf("%q", ref) + `,` + op
		case "schemas":
			op = `"get":{"operationId":"List","parameters":[{"name":"q","in":"query","schema":` + value + `}],"responses":{}}`
		}
		_, err := parseInput(t, `{"paths":{"/items":{`+op+`}}}`, ".json", nil)
		if err == nil {
			t.Fatalf("%s accepted an external reference", kind)
		}
		for _, secret := range []string{marker, url.QueryEscape(marker)} {
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("%s diagnostic exposed a credential", kind)
			}
		}
	}
}
