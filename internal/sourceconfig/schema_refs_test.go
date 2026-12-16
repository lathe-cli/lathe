package sourceconfig

import (
	"fmt"
	"strings"
	"testing"
)

const schemaRefsSource = `sources:
  demo:
    local_path: ../api
    backend: openapi3
    openapi3:
      files: [./api.yaml]
      schema_refs:
`

func TestLoadSchemaRefs(t *testing.T) {
	cfg, err := loadSources(t, schemaRefsSource+`        https://schemas.example.net/v1: schema/root.json
        https://schemas.example.net:443/v2: schema/root.json
`)
	if err != nil {
		t.Fatal(err)
	}
	if refs := cfg.Sources["demo"].OpenAPI3.SchemaRefs; len(refs) != 2 || refs["https://schemas.example.net/v1"] != "schema/root.json" || refs["https://schemas.example.net:443/v2"] != "schema/root.json" {
		t.Fatal("schema aliases did not retain their exact keys")
	}
}

func TestLoadRejectsInvalidSchemaRefs(t *testing.T) {
	const valid = "https://schemas.example.net/marker"
	for _, key := range []string{
		"", "marker", "http://schemas.example.net/marker", "https:///marker", "https://:443/marker", "https://marker@schemas.example.net/",
		valid + "?", valid + "?marker", valid + "#", valid + "#/definitions/X", valid + "\n", valid + "\u007f", valid + " ", valid + "%zz", valid + "\\x",
	} {
		requireSchemaRefsError(t, key, "schema.json", "key")
	}
	for _, value := range []string{
		"", ".", "..", "a/../b", "a/./b", "./schema.json", "a//b", "dir/", "/absolute", "C:/absolute", `a\b`, "schema\nfile",
		"sync-state.yaml", "sync-state.yaml/nested", "api.yaml", "api.yaml/nested",
	} {
		requireSchemaRefsError(t, valid, value, "path")
	}
}

func requireSchemaRefsError(t *testing.T, key, value, class string) {
	t.Helper()
	_, err := loadSources(t, schemaRefsSource+fmt.Sprintf("        %q: %q\n", key, value))
	if err == nil {
		t.Fatalf("invalid schema reference %s accepted", class)
	}
	for _, want := range []string{`source "demo"`, "openapi3.schema_refs", class} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in schema reference diagnostic", want)
		}
	}
	if strings.Contains(err.Error(), "marker") || strings.Contains(err.Error(), "example.net") {
		t.Error("schema reference diagnostic exposes the URL")
	}
}
