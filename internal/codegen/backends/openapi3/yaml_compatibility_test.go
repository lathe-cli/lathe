package openapi3

import (
	"strings"
	"testing"
)

func TestYAMLScalarTextCompatibility(t *testing.T) {
	input := `servers:
  - url: https://example.invalid:{port}
    variables:
      port: {default: 8443}
paths:
  /items:
    get:
      operationId: 2024
      summary: 0xFF
      description: true
      parameters:
        - name: count
          in: query
          description: 42
          schema: {type: string}
      responses: {}
`
	mod, err := parseInput(t, input, ".yaml", nil)
	if err != nil {
		t.Fatal(err)
	}
	op := mod.Operations[0]
	if op.OperationID != "2024" || op.Summary != "0xFF" || op.Description != "true" || op.Parameters[0].Description != "42" {
		t.Fatalf("YAML scalar text changed: %+v", op)
	}
	if _, err := parseInput(t, strings.Replace(input, "schema: {type: string}", "required: off\n          schema: {type: string}", 1), ".yaml", nil); err == nil {
		t.Fatal("YAML 1.1 boolean accepted in a boolean field")
	}
	json := `{"paths":{"/items":{"get":{"operationId":"List","summary":2024,"responses":{}}}}}`
	if _, err := parseInput(t, json, ".json", nil); err == nil {
		t.Fatal("JSON number accepted in a string field")
	}
}

func TestInlineObjectsKeepUnknownFieldCompatibility(t *testing.T) {
	input := `{"paths":{"/items":{"post":{"operationId":"Create","requestBody":{"example":{},"content":{"application/json":{"schema":{"type":"string"}}}},"responses":{"200":{"schema":{"type":"string"}}}}}}}`
	if _, err := parseInput(t, input, ".json", nil); err != nil {
		t.Fatal(err)
	}
}

func TestFailedParameterReferenceDoesNotCascade(t *testing.T) {
	input := `{"paths":{"/items":{"get":{"operationId":"List","parameters":[{"$ref":"#/components/parameters/Missing"}],"responses":{}}}}}`
	_, err := parseInput(t, input, ".json", nil)
	if err == nil || strings.Contains(err.Error(), "requires a name") || strings.Contains(err.Error(), "location") {
		t.Fatalf("expected only the unresolved reference: %v", err)
	}
}
