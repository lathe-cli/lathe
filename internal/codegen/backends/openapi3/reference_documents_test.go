package openapi3

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lathe-cli/lathe/internal/codegen/normalize"
	"github.com/lathe-cli/lathe/internal/sourceconfig"
	"github.com/lathe-cli/lathe/pkg/runtime"
)

func TestComponentReferencesStayWithinDocument(t *testing.T) {
	dir := t.TempDir()
	src := &sourceconfig.Source{Name: "api", OpenAPI3: &sourceconfig.OpenAPI3Config{}}
	for _, name := range []string{"first", "second"} {
		file := name + ".json"
		input := fmt.Sprintf(`{"paths":{%q:{"$ref":"#/components/pathItems/Shared"}},"components":{"pathItems":{"Shared":{"post":{"operationId":%q,"requestBody":{"$ref":"#/components/requestBodies/Shared"},"responses":{"200":{"$ref":"#/components/responses/Shared"}}}}},"requestBodies":{"Shared":{"content":{"application/json":{"schema":{"$ref":"#/components/schemas/Shared"}}}}},"responses":{"Shared":{"content":{"application/json":{"schema":{"$ref":"#/components/schemas/Shared"}}}}},"schemas":{"Shared":{"type":"object","properties":{%q:{"type":"string"}}}}}}`, "/"+name, name, name)
		if err := os.WriteFile(filepath.Join(dir, file), []byte(input), 0o600); err != nil {
			t.Fatal(err)
		}
		src.OpenAPI3.Files = append(src.OpenAPI3.Files, file)
	}
	mod, err := Parse(src, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(mod.Operations) != 2 {
		t.Fatalf("operations = %+v", mod.Operations)
	}
	for _, spec := range normalize.Normalize(mod) {
		resolved := runtime.ResolveSchema(spec.RequestBody.Schema, spec.RequestBody.Defs)
		if resolved == nil || resolved.Properties[spec.OperationID] == nil {
			t.Fatalf("%s inherited another document's schema: %+v", spec.OperationID, spec)
		}
	}
}

func TestUnusedComponentsAndExcludedOperationsAreNotDecoded(t *testing.T) {
	input := `{"paths":{"/ok":{"get":{"operationId":"OK","responses":{}}},"/bad":{"post":{"operationId":"Bad","requestBody":{"$ref":"#/components/requestBodies/Bad"},"responses":{"200":{"$ref":"#/components/responses/Bad"}}}},"/remote":{"$ref":"https://example.invalid/path.json"}},"components":{"requestBodies":{"Bad":false},"responses":{"Bad":[]},"schemas":{"Bad":{"type":["integer","boolean"]}},"pathItems":{"Bad":{"$ref":"#/components/pathItems/Bad"}}}}`
	mod, err := parseInput(t, input, ".json", &sourceconfig.OpenAPIExpose{OperationIDs: []string{"OK"}})
	if err != nil || len(mod.Operations) != 1 {
		t.Fatalf("unused definitions failed generation: %+v, %v", mod, err)
	}
}

func TestDiagnosticsAcrossDocumentsFollowSourceOrder(t *testing.T) {
	dir := t.TempDir()
	src := &sourceconfig.Source{Name: "api", OpenAPI3: &sourceconfig.OpenAPI3Config{Files: []string{"b.yaml", "a.yaml"}}}
	for _, file := range src.OpenAPI3.Files {
		input := "paths:\n  /items:\n    post:\n      operationId: Create\n      requestBody:\n        $ref: '#/components/requestBodies/Missing'\n"
		if err := os.WriteFile(filepath.Join(dir, file), []byte(input), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	_, err := Parse(src, dir)
	if err == nil {
		t.Fatal("missing references accepted")
	}
	message := err.Error()
	a, b := strings.Index(message, "a.yaml:6:15:"), strings.Index(message, "b.yaml:6:15:")
	if a < 0 || b <= a {
		t.Fatalf("diagnostics were not batched in source order: %s", message)
	}
}

func TestSchemaPointerEscapesAndRecursiveSchemas(t *testing.T) {
	input := `{"paths":{"/items":{"post":{"operationId":"Create","requestBody":{"content":{"application/json":{"schema":{"$ref":"#/components/schemas/A~1B~0C"}}}},"responses":{}}}},"components":{"schemas":{"A/B~C":{"type":"object","properties":{"child":{"$ref":"#/components/schemas/A~1B~0C"},"name":{"type":"string"}}}}}}`
	mod, err := parseInput(t, input, ".json", nil)
	if err != nil {
		t.Fatal(err)
	}
	body := normalize.Normalize(mod)[0].RequestBody
	got := runtime.ResolveSchema(body.Schema, body.Defs)
	if got == nil || got.Properties["name"] == nil || got.Properties["child"] == nil {
		t.Fatalf("escaped or recursive schema lost: %+v", got)
	}
}

func TestSchemaAliasesRejectInvalidTargetsAndPreserveParameters(t *testing.T) {
	for _, target := range []string{`{"$ref":"#/components/schemas/Alias"}`, `{"$ref":"https://example.invalid/schema"}`, `{"$ref":"#/components/schemas/Missing"}`, `false`} {
		input := fmt.Sprintf(`{"paths":{"/items":{"get":{"operationId":"List","parameters":[{"in":"query","name":"count","schema":{"$ref":"#/components/schemas/Alias"}}],"responses":{}}}},"components":{"schemas":{"Alias":%s}}}`, target)
		if _, err := parseInput(t, input, ".json", nil); err == nil {
			t.Fatalf("invalid schema alias accepted: %s", target)
		}
	}
	input := `{"paths":{"/items":{"get":{"operationId":"List","parameters":[{"in":"query","name":"count","schema":{"$ref":"#/components/schemas/Alias"}}],"responses":{}}}},"components":{"schemas":{"Alias":{"$ref":"#/components/schemas/Count"},"Count":{"type":"integer","format":"int64","default":2,"enum":[1,2,3]}}}}`
	mod, err := parseInput(t, input, ".json", nil)
	if err != nil {
		t.Fatal(err)
	}
	param := mod.Operations[0].Parameters[0]
	if param.Type != "integer" || param.Format != "int64" || param.Default != "2" || len(param.Enum) != 3 {
		t.Fatalf("parameter schema alias lost metadata: %+v", param)
	}
}

func TestYAMLNumericDefaultsKeepTheirNativeFormatting(t *testing.T) {
	input := "paths:\n  /items:\n    get:\n      operationId: List\n      parameters:\n        - name: count\n          in: query\n          schema:\n            type: integer\n            default: 1000000\n            enum: [1000000, 9007199254740993]\n      responses: {}\n"
	mod, err := parseInput(t, input, ".yaml", nil)
	if err != nil {
		t.Fatal(err)
	}
	param := mod.Operations[0].Parameters[0]
	if param.Default != "1000000" || len(param.Enum) != 2 || param.Enum[0] != "1000000" || param.Enum[1] != "9007199254740993" {
		t.Fatalf("YAML numeric defaults changed: %+v", param)
	}
}

func TestPathsWithoutOperationsSkipParameterReferences(t *testing.T) {
	for _, item := range []string{
		`{"parameters":[{"$ref":"#/components/parameters/Missing"}]}`,
		`{"$ref":"#/components/pathItems/Empty"}`,
	} {
		input := `{"paths":{"/ok":{"get":{"operationId":"OK","responses":{}}},"/empty":` + item + `},"components":{"pathItems":{"Empty":{"parameters":[{"$ref":"#/components/parameters/Missing"}]}}}}`
		mod, err := parseInput(t, input, ".json", nil)
		if err != nil || len(mod.Operations) != 1 {
			t.Fatalf("empty Path Item resolved unused parameters: %+v, %v", mod, err)
		}
		input = strings.Replace(input, `"parameters":`, `"get":{"operationId":"Broken","responses":{}},"parameters":`, 1)
		if _, err := parseInput(t, input, ".json", nil); err == nil {
			t.Fatal("exposed operation accepted an invalid path parameter reference")
		}
	}
}
