package openapi3

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/lathe-cli/lathe/internal/sourceconfig"
)

func TestParameterReferencesMatchInline(t *testing.T) {
	definitions := `"Version":{"name":"Connect-Protocol-Version","in":"header","required":true,"description":"protocol","schema":{"type":"string","enum":["1"],"default":"1"}},"ID":{"name":"id","in":"path","required":true,"schema":{"type":"string"}},"Query":{"name":"filter","in":"query","style":"form","explode":false,"schema":{"type":"array"}},"Cookie":{"name":"region","in":"cookie","schema":{"type":"string"}}`
	inline := []string{
		`{"name":"id","in":"path","required":true,"schema":{"type":"string"}}`,
		`{"name":"filter","in":"query","style":"form","explode":false,"schema":{"type":"array"}}`,
		`{"name":"region","in":"cookie","schema":{"type":"string"}}`,
		`{"name":"Connect-Protocol-Version","in":"header","required":true,"description":"protocol","schema":{"type":"string","enum":["1"],"default":"1"}}`,
	}
	input := `{"paths":{"/items/{id}":{"parameters":[%s,%s,%s],"post":{"operationId":"Create","parameters":[%s,{"name":"filter","in":"query","schema":{"type":"integer"}}],"responses":{"200":{}}}}},"components":{"parameters":{%s}}}`
	want, err := parseInput(t, fmt.Sprintf(input, inline[0], inline[1], inline[2], inline[3], definitions), ".json", nil)
	if err != nil {
		t.Fatal(err)
	}
	ref := func(name string) string { return `{"$ref":"#/components/parameters/` + name + `"}` }
	got, err := parseInput(t, fmt.Sprintf(input, ref("ID"), ref("Query"), ref("Cookie"), ref("Version"), definitions), ".json", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("referenced parameters = %+v, inline = %+v", got.Operations[0].Parameters, want.Operations[0].Parameters)
	}
}

func TestParameterReferenceBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, ref, definitions string
		valid                  bool
	}{
		{"chain", "Alias", `"Alias":{"$ref":"#/components/parameters/Value"},"Value":{"name":"id","in":"query","schema":{"type":"string"}}`, true},
		{"escaped", "A~1B~0C", `"A/B~C":{"name":"id","in":"query"}`, true},
		{"missing", "Missing", ``, false},
		{"cycle", "A", `"A":{"$ref":"#/components/parameters/B"},"B":{"$ref":"#/components/parameters/A"}`, false},
		{"null", "A", `"A":null`, false},
		{"wrong-type", "A", `"A":{"type":"string"}`, false},
		{"bad-escape", "A~2B", `"A~2B":{"name":"id","in":"query"}`, false},
		{"external", "A", `"A":{"$ref":"https://example.invalid/parameters.json"}`, false},
		{"wrong-section", "A", `"A":{"$ref":"#/components/schemas/Value"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := fmt.Sprintf(`{"paths":{"/items":{"get":{"operationId":"List","parameters":[{"$ref":"#/components/parameters/%s"}],"responses":{"200":{}}}}},"components":{"parameters":{%s}}}`, tc.ref, tc.definitions)
			_, err := parseInput(t, input, ".json", nil)
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%v, error=%v", tc.valid, err)
			}
		})
	}
}

func TestParameterReferencesStayWithinDocument(t *testing.T) {
	dir := t.TempDir()
	src := &sourceconfig.Source{Name: "api", OpenAPI3: &sourceconfig.OpenAPI3Config{}}
	for _, name := range []string{"first", "second"} {
		file := name + ".yaml"
		input := fmt.Sprintf(`paths:
  /%s:
    parameters:
      - $ref: '#/components/parameters/Shared'
    get:
      operationId: %s
      responses: {}
components:
  parameters:
    Shared:
      name: X-Source
      in: header
      schema:
        type: string
        default: %s
`, name, name, name)
		if err := os.WriteFile(filepath.Join(dir, file), []byte(input), 0o600); err != nil {
			t.Fatal(err)
		}
		src.OpenAPI3.Files = append(src.OpenAPI3.Files, file)
	}
	mod, err := Parse(src, dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range mod.Operations {
		if len(op.Parameters) != 1 || op.Parameters[0].Default != op.OperationID {
			t.Fatalf("%s inherited another document's parameter: %+v", op.OperationID, op.Parameters)
		}
	}
}
