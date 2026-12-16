package openapi3

import (
	"github.com/lathe-cli/lathe/internal/codegen/normalize"
	"github.com/lathe-cli/lathe/internal/testutil"
	"github.com/lathe-cli/lathe/pkg/runtime"
	"strings"
	"testing"
)

func TestParse_OpenAPI31NullableTypeArray(t *testing.T) {
	mod, err := parseInput(t, openapi31NullableTypeArrayJSON, ".json", nil)
	testutil.Require(t, err == nil, "Parse: %v", err)
	if got := mod.Operations[0].Parameters[0].Type; got != "boolean" {
		t.Fatalf("parameter type = %q, want boolean", got)
	}
	if got := mod.Operations[0].Responses["200"].Schema.Properties["name"].Type; got != "string" {
		t.Fatalf("property type = %q, want string", got)
	}
	testutil.Require(t, mod.Operations[0].Responses["200"].Schema.Properties["name"].Nullable, "nullable type array lost nullability")
}
func TestParse_OpenAPI31SchemaFidelity(t *testing.T) {
	input := `{
  "openapi": "3.1.0",
  "paths": {
    "/widgets": {
      "post": {
        "operationId": "Widget_Create",
        "requestBody": {
          "content": {
            "application/json": {
              "schema": {
                "type": "object",
                "properties": {
                  "nickname": {"anyOf": [{"type": "string"}, {"type": "null"}]},
                  "choice": {"oneOf": [{"type": "string"}, {"type": "integer"}]},
                  "exclusive_null": {"oneOf": [{"type": ["string", "null"]}, {"type": "null"}]},
                  "metadata": {"type": "object", "additionalProperties": {"type": "string"}},
                  "freeform": {"type": "object", "additionalProperties": true},
                  "closed": {"type": "object", "additionalProperties": false},
                  "related": {"anyOf": [{"$ref": "#/components/schemas/Base"}, {"type": "null"}]},
                  "extended": {
                    "$ref": "#/components/schemas/Base",
                    "properties": {"id": {"type": "string", "nullable": true}}
                  },
                  "composed": {"allOf": [
                    {"type": "object", "properties": {"id": {"type": "string"}}},
                    {"type": "object", "properties": {"name": {"type": "string"}}}
                  ]}
                }
              }
            }
          }
        },
        "responses": {"201": {}}
      }
    }
  },
  "components": {
    "schemas": {
      "Base": {"type": "object", "properties": {"id": {"type": "string"}}}
    }
  }
}`
	body := parseNormalized(t, input)[0].RequestBody
	schema := body.Schema
	if nickname := schema.Properties["nickname"]; nickname.Type != "string" || !nickname.Nullable {
		t.Fatalf("nickname = %#v, want nullable string", nickname)
	}
	if choice := schema.Properties["choice"]; len(choice.OneOf) != 2 || choice.OneOf[0].Type != "string" || choice.OneOf[1].Type != "integer" {
		t.Fatalf("choice = %#v, want string/integer oneOf", choice)
	}
	if exclusive := schema.Properties["exclusive_null"]; len(exclusive.OneOf) != 2 || !exclusive.OneOf[0].Nullable || exclusive.OneOf[1].Type != "null" {
		t.Fatalf("exclusive_null = %#v, want both oneOf branches", exclusive)
	}
	metadata := schema.Properties["metadata"].AdditionalProperties
	testutil.Require(t, metadata != nil && metadata.Schema != nil && metadata.Schema.Type == "string", "metadata additionalProperties = %#v, want string schema", metadata)
	if freeform := schema.Properties["freeform"].AdditionalProperties; freeform == nil || !freeform.Allowed || freeform.Schema != nil {
		t.Fatalf("freeform additionalProperties = %#v, want true", freeform)
	}
	if closed := schema.Properties["closed"].AdditionalProperties; closed == nil || closed.Allowed || closed.Schema != nil {
		t.Fatalf("closed additionalProperties = %#v, want false", closed)
	}
	defs := body.Defs
	if related := runtime.ResolveSchema(schema.Properties["related"], defs); related == nil || !related.Nullable || related.Properties["id"] == nil || related.Properties["id"].Type != "string" {
		t.Fatalf("related = %#v, want expanded nullable Base", related)
	}
	extended := schema.Properties["extended"]
	ext0 := runtime.ResolveSchema(extended.AllOf[0], defs)
	ext1 := runtime.ResolveSchema(extended.AllOf[1], defs)
	testutil.Require(t, extended != nil && len(extended.AllOf) == 2 && ext0 != nil && ext1 != nil && ext0.Properties["id"] != nil && !ext0.Properties["id"].Nullable && ext1.Properties["id"] != nil && ext1.Properties["id"].Nullable, "extended = %#v, want referenced and sibling constraints", extended)
	c0 := runtime.ResolveSchema(schema.Properties["composed"].AllOf[0], defs)
	c1 := runtime.ResolveSchema(schema.Properties["composed"].AllOf[1], defs)
	if composed := schema.Properties["composed"]; len(composed.AllOf) != 2 || c0 == nil || c0.Properties["id"].Type != "string" || c1 == nil || c1.Properties["name"].Type != "string" {
		t.Fatalf("composed = %#v, want both allOf branches", composed)
	}
}

func TestParse_NullableEnumAnyOfBecomesBodyFlagSchema(t *testing.T) {
	input := `{
  "openapi": "3.1.0",
  "paths": {
    "/keys/{id}/limits": {
      "patch": {
        "operationId": "updateLimits",
        "parameters": [{"name": "id", "in": "path", "required": true, "schema": {"type": "string"}}],
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": {
                "type": "object",
                "properties": {
				  "budgetDuration": {"description": "Budget duration", "anyOf": [{"type": "string", "enum": ["daily", "weekly", "monthly"]}, {"type": "null"}]},
                  "maxBudgetUsd": {"anyOf": [{"type": "number"}, {"type": "null"}]}
                }
              }
            }
          }
        },
        "responses": {"200": {}}
      }
    }
  }
}`
	spec := parseNormalized(t, input)[0]
	duration := spec.RequestBody.Schema.Properties["budgetDuration"]
	testutil.Require(t, duration.Type == "string" && duration.Nullable && len(duration.Enum) == 3 && duration.Enum[0] == "daily", "budgetDuration = %#v", duration)
	testutil.Require(t, spec.RequestBody.Schema.Properties["maxBudgetUsd"].Type == "number" && spec.RequestBody.Schema.Properties["maxBudgetUsd"].Nullable, "maxBudgetUsd = %#v", spec.RequestBody.Schema.Properties["maxBudgetUsd"])
	got, _, err := normalize.ExpandJSONBodyFlags(spec)
	testutil.Require(t, err == nil, "%v", err)
	testutil.Require(t, len(got) == 2 && got[0].Flag == "budget-duration" && got[0].Enum[0] == "daily" && strings.Contains(got[0].Help, "Budget duration") && got[1].GoType == "float64", "flags = %#v", got)
}
func TestParse_RejectsOpenAPI31MultiTypeUnion(t *testing.T) {
	_, err := parseInput(t, openapi31MultiTypeUnionJSON, ".json", nil)
	testutil.Require(t, err != nil, "Parse succeeded, want unsupported union error")
	testutil.Require(t, strings.Contains(err.Error(), "unsupported schema type union"), "error = %v, want unsupported schema type union", err)
}
