package openapi3

import (
	"fmt"
	"github.com/lathe-cli/lathe/internal/codegen/normalize"
	"github.com/lathe-cli/lathe/internal/codegen/rawir"
	"github.com/lathe-cli/lathe/internal/sourceconfig"
	"github.com/lathe-cli/lathe/internal/testutil"
	"github.com/lathe-cli/lathe/pkg/runtime"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParse_Golden(t *testing.T) {
	cases := []struct {
		name  string
		input string
		ext   string
	}{
		{"petstore-min", petstoreMinJSON, ".json"},
		{"ref-resolution", refResolutionJSON, ".json"},
		{"path-and-query-params", pathAndQueryJSON, ".json"},
		{"request-body", requestBodyJSON, ".json"},
		{"request-body-non-json", requestBodyNonJSON, ".json"},
		{"path-level-params", pathLevelParamsJSON, ".json"},
		{"yaml-input", petstoreMinYAML, ".yaml"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mod, err := parseInput(t, tc.input, tc.ext, nil)
			testutil.Require(t, err == nil, "Parse: %v", err)
			testutil.AssertRawModuleGolden(t, tc.name, mod)
		})
	}
}

func TestParse_ExposeOperationIDs(t *testing.T) {
	input := `{
  "openapi": "3.0.3",
  "paths": {
    "/pets": {"get": {"operationId": "Pet_List", "responses": {"200": {}}}},
    "/pets/{id}": {"get": {"operationId": "Pet_Get", "responses": {"200": {}}}},
    "/health": {"get": {"operationId": "Health_Get", "responses": {"200": {}}}}
  }
}`
	mod, err := parseInput(t, input, ".json", &sourceconfig.OpenAPIExpose{OperationIDs: []string{"Pet_Get", "Pet_List"}})
	testutil.Require(t, err == nil, "Parse: %v", err)
	got := map[string]bool{}
	for _, op := range mod.Operations {
		got[op.OperationID] = true
	}
	testutil.Require(t, reflect.DeepEqual(got, map[string]bool{"Pet_Get": true, "Pet_List": true}), "operations = %#v", got)
}

func TestParse_ExposeOperationIDsFailsClosed(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{"unmatched", `{
  "openapi": "3.0.3",
  "paths": {"/pets": {"get": {"operationId": "Pet_List", "responses": {"200": {}}}}}
}`, "matched no operations"},
		{"ambiguous", `{
  "openapi": "3.0.3",
  "paths": {"/pets": {"get": {"operationId": "Pet_Get", "responses": {"200": {}}}}}
}`, "duplicate GET /pets"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			syncDir := t.TempDir()
			testutil.NoError(t, os.WriteFile(filepath.Join(syncDir, "openapi.json"), []byte(tc.input), 0o644))
			files := []string{"openapi.json"}
			if tc.name == "ambiguous" {
				testutil.NoError(t, os.WriteFile(filepath.Join(syncDir, "duplicate.json"), []byte(tc.input), 0o644))
				files = append(files, "duplicate.json")
			}
			src := &sourceconfig.Source{
				Name: "demo",
				OpenAPI3: &sourceconfig.OpenAPI3Config{
					Files:  files,
					Expose: &sourceconfig.OpenAPIExpose{OperationIDs: []string{"Pet_Get"}},
				},
			}
			if _, err := Parse(src, syncDir); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Parse error = %v", err)
			}
		})
	}
}

func TestParse_ResponseContentSelectionIsDeterministic(t *testing.T) {
	syncDir := t.TempDir()
	input := `{
  "openapi": "3.0.3",
  "paths": {
    "/exports": {
      "get": {
        "operationId": "Export_Get",
        "responses": {
          "201": {
            "content": {
              "text/plain": {"schema": {"type": "string"}},
              "application/xml": {
                "schema": {"type": "object", "properties": {"id": {"type": "string"}}}
              }
            }
          }
        }
      }
    }
  }
}`
	testutil.NoError(t, os.WriteFile(filepath.Join(syncDir, "openapi.json"), []byte(input), 0o644))
	src := &sourceconfig.Source{
		Name:     "demo",
		OpenAPI3: &sourceconfig.OpenAPI3Config{Files: []string{"openapi.json"}},
	}

	for i := 0; i < 100; i++ {
		mod, err := Parse(src, syncDir)
		testutil.Require(t, err == nil, "Parse: %v", err)
		response := mod.Operations[0].Responses["201"]
		testutil.Require(t, response.MediaType == "application/xml", "iteration %d: media type = %q, want application/xml", i, response.MediaType)
		testutil.Require(t, response.Schema != nil && response.Schema.Type == "object" && response.Schema.Properties["id"] != nil, "iteration %d: schema = %#v, want application/xml schema", i, response.Schema)
	}
}

func TestParse_ServerBasePathCompatibility(t *testing.T) {
	tests := []struct {
		name          string
		server        string
		variables     string
		wantPath      string
		wantUse       string
		wantOperation string
	}{
		{
			name:          "templated absolute URL",
			server:        "https://{environment}.example.com/api/{version}",
			variables:     `,"variables":{"environment":{"default":"prod"},"version":{"default":"v3"}}`,
			wantPath:      "/api/v3/widgets",
			wantUse:       "get-widgets",
			wantOperation: "getWidgets",
		},
		{
			name:          "ambiguous scheme-less URL",
			server:        "api.example.com/v1",
			wantPath:      "/widgets",
			wantUse:       "get-widgets",
			wantOperation: "getWidgets",
		},
		{
			name:          "encoded path separator",
			server:        "https://example.com/api%2Fv1",
			wantPath:      "/api%2Fv1/widgets",
			wantUse:       "get-widgets",
			wantOperation: "getWidgets",
		},
		{
			name:          "encoded query delimiter",
			server:        "/api%3Ftenant",
			wantPath:      "/api%3Ftenant/widgets",
			wantUse:       "get-widgets",
			wantOperation: "getWidgets",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			input := fmt.Sprintf(`{
  "openapi": "3.0.3",
  "servers": [{"url": %q%s}],
  "paths": {
    "/widgets": {
      "get": {"responses": {"200": {}}}
    }
  }
}`, tt.server, tt.variables)
			specs := parseNormalized(t, input)
			if got := specs[0].PathTpl; got != tt.wantPath {
				t.Fatalf("path = %q, want %q", got, tt.wantPath)
			}
			if got := specs[0].Use; got != tt.wantUse {
				t.Fatalf("use = %q, want %q", got, tt.wantUse)
			}
			if got := specs[0].OperationID; got != tt.wantOperation {
				t.Fatalf("operation id = %q, want %q", got, tt.wantOperation)
			}
		})
	}
}

func TestParse_ServerOverridePrecedence(t *testing.T) {
	input := `{
  "openapi": "3.0.3",
  "servers": [{"url": "/api/v1"}],
  "paths": {
    "/root": {
      "get": {"operationId": "Root_Get", "responses": {"200": {}}}
    },
    "/health": {
      "servers": [{"url": "/"}],
      "get": {"operationId": "Health_Get", "responses": {"200": {}}}
    },
    "/widgets": {
      "servers": [{"url": "/api/v2"}],
      "get": {
        "operationId": "Widget_Get",
        "servers": [{"url": "/api/v3"}],
        "responses": {"200": {}}
      },
      "post": {"operationId": "Widget_Create", "responses": {"200": {}}}
    }
  }
}`
	want := map[string]string{
		"Root_Get":      "/api/v1/root",
		"Health_Get":    "/health",
		"Widget_Get":    "/api/v3/widgets",
		"Widget_Create": "/api/v2/widgets",
	}
	for _, spec := range parseNormalized(t, input) {
		if got := spec.PathTpl; got != want[spec.OperationID] {
			t.Errorf("%s path = %q, want %q", spec.OperationID, got, want[spec.OperationID])
		}
		delete(want, spec.OperationID)
	}
	testutil.Require(t, len(want) == 0, "missing operations: %v", want)
}

func TestParse_SecuritySemantics(t *testing.T) {
	cases := []struct {
		name              string
		documentSecurity  string
		operationSecurity string
		wantUnspecified   bool
		wantPublic        bool
		wantCount         int
		wantScopes        []string
	}{
		// A document that never mentions security has not declared its
		// operations public; it has said nothing. Only an empty requirement
		// list is an explicit "no auth needed".
		{name: "absent is unspecified", wantUnspecified: true},
		{name: "document inherited", documentSecurity: `,"security":[{"oauth":["read"]}]`, wantScopes: []string{"read"}, wantCount: 1},
		{name: "document empty is public", documentSecurity: `,"security":[]`, wantPublic: true},
		{name: "operation empty is public", documentSecurity: `,"security":[{"oauth":["read"]}]`, operationSecurity: `,"security":[]`, wantPublic: true},
		{name: "anonymous only", operationSecurity: `,"security":[{}]`, wantPublic: true, wantCount: 1},
		{name: "anonymous or named", operationSecurity: `,"security":[{},{"oauth":["read"]}]`, wantPublic: true, wantScopes: []string{"read"}, wantCount: 2},
		{name: "operation overrides document", documentSecurity: `,"security":[{"oauth":["read"]}]`, operationSecurity: `,"security":[{"oauth":["write"]}]`, wantScopes: []string{"write"}, wantCount: 1},
		{name: "operation declared without document", operationSecurity: `,"security":[{"oauth":["write"]}]`, wantScopes: []string{"write"}, wantCount: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			input := `{"openapi":"3.0.3"` + tc.documentSecurity + `,"paths":{"/health":{"get":{"operationId":"Health_Get"` + tc.operationSecurity + `,"responses":{"200":{}}}}}}`
			security := parseNormalized(t, input)[0].Security
			if tc.wantUnspecified {
				testutil.Require(t, security == nil, "security = %#v, want nil so the runtime keeps requiring auth", security)
				return
			}
			testutil.Require(t, security != nil && security.Public == tc.wantPublic && reflect.DeepEqual(security.Scopes, tc.wantScopes), "security = %#v, want public=%t scopes=%v", security, tc.wantPublic, tc.wantScopes)
			testutil.Require(t, len(security.Requirements) == tc.wantCount, "security requirement count = %d, want %d", len(security.Requirements), tc.wantCount)
		})
	}
}

func TestParse_SecurityRequirements(t *testing.T) {
	schemes := `"components":{"securitySchemes":{"bearerAuth":{"type":"http","scheme":"Bearer","description":"omit"},"apiKeyAuth":{"type":"apiKey","in":"header","name":"X-API-Key"},"tenantKey":{"type":"apiKey","in":"header","name":"X-Tenant-Key","x-example":"omit"}}}`
	bearer := runtime.SecurityScheme{Name: "bearerAuth", Type: "http", Scheme: "bearer"}
	bearerRead := bearer
	bearerRead.Scopes = []string{"read"}
	apiKey := runtime.SecurityScheme{Name: "apiKeyAuth", Type: "apiKey", In: "header", Param: "X-API-Key"}
	tenant := runtime.SecurityScheme{Name: "tenantKey", Type: "apiKey", In: "header", Param: "X-Tenant-Key"}
	cases := []struct {
		name     string
		security string
		want     *runtime.SecurityHint
	}{
		{
			name:     "or",
			security: `[{"bearerAuth":["read"]},{"apiKeyAuth":[]}]`,
			want: &runtime.SecurityHint{
				Scopes: []string{"read"},
				Requirements: []runtime.SecurityRequirement{
					{Schemes: []runtime.SecurityScheme{bearerRead}},
					{Schemes: []runtime.SecurityScheme{apiKey}},
				},
			},
		},
		{
			name:     "and",
			security: `[{"tenantKey":[],"bearerAuth":[]}]`,
			want: &runtime.SecurityHint{Requirements: []runtime.SecurityRequirement{{
				Schemes: []runtime.SecurityScheme{bearer, tenant},
			}}},
		},
		{
			name:     "anonymous alternative",
			security: `[{},{"bearerAuth":[]}]`,
			want: &runtime.SecurityHint{
				Public: true,
				Requirements: []runtime.SecurityRequirement{
					{},
					{Schemes: []runtime.SecurityScheme{bearer}},
				},
			},
		},
		{
			name:     "empty object is public",
			security: `[{}]`,
			want:     &runtime.SecurityHint{Public: true, Requirements: []runtime.SecurityRequirement{{}}},
		},
		{
			name:     "undefined name",
			security: `[{"missing":[]}]`,
			want: &runtime.SecurityHint{Requirements: []runtime.SecurityRequirement{{
				Schemes: []runtime.SecurityScheme{{Name: "missing"}},
			}}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			input := `{"openapi":"3.0.3",` + schemes + `,"paths":{"/items":{"get":{"operationId":"Items_Get","security":` + tc.security + `,"responses":{"200":{}}}}}}`
			got := parseNormalized(t, input)[0].Security
			testutil.Require(t, reflect.DeepEqual(got, tc.want), "security = %#v\nwant %#v", got, tc.want)
		})
	}
}

func parseNormalized(t *testing.T, input string) []runtime.CommandSpec {
	t.Helper()
	mod, err := parseInput(t, input, ".json", nil)
	testutil.Require(t, err == nil, "Parse: %v", err)
	specs := normalize.Normalize(mod)
	testutil.Require(t, len(specs) != 0, "Normalize produced no commands")
	return specs
}

func TestParse_ParameterSerialization(t *testing.T) {
	input := `
openapi: "3.0.3"
paths:
  /items/{id}:
    get:
      operationId: Items_Get
      parameters:
        - name: id
          in: path
          required: true
          style: label
          explode: false
          schema:
            type: string
        - name: roles
          in: query
          style: form
          explode: false
          allowReserved: true
          schema:
            type: array
            items:
              type: string
        - name: tenant
          in: cookie
          schema:
            type: string
      responses:
        "200":
          description: OK
`
	mod, err := parseInput(t, input, ".yaml", nil)
	testutil.NoError(t, err)
	testutil.Require(t, len(mod.Operations) == 1, "operations = %d", len(mod.Operations))
	byName := map[string]rawir.RawParameter{}
	for _, param := range mod.Operations[0].Parameters {
		byName[param.Name] = param
	}
	id := byName["id"]
	testutil.Check(t, id.Style == "label" && id.Explode != nil && !*id.Explode && !id.AllowReserved, "id = %+v", id)
	roles := byName["roles"]
	testutil.Check(t, roles.In == "query" && roles.Type == "array" && roles.Style == "form" && roles.Explode != nil && !*roles.Explode && roles.AllowReserved, "roles = %+v", roles)
	tenant := byName["tenant"]
	testutil.Check(t, tenant.In == "cookie" && tenant.Type == "string" && tenant.Style == "" && tenant.Explode == nil && !tenant.AllowReserved, "tenant = %+v", tenant)
}

func parseInput(t *testing.T, input, ext string, expose *sourceconfig.OpenAPIExpose) (*rawir.RawModule, error) {
	t.Helper()
	dir := t.TempDir()
	file := "openapi" + ext
	testutil.NoError(t, os.WriteFile(filepath.Join(dir, file), []byte(input), 0o644))
	return Parse(&sourceconfig.Source{Name: "demo", OpenAPI3: &sourceconfig.OpenAPI3Config{Files: []string{file}, Expose: expose}}, dir)
}

func TestParse_TagDescriptions(t *testing.T) {
	for _, tc := range []struct{ input, ext string }{
		{`{"openapi":"3.0.3","tags":[{"name":"Users","description":"Manage user accounts"}],"paths":{"/users":{"get":{"operationId":"listUsers","tags":["Users"],"responses":{}}},"/other":{"get":{"operationId":"listOther","tags":["Other"],"responses":{}}}}}`, ".json"},
		{"openapi: 3.0.3\ntags:\n  - name: Users\n    description: Manage user accounts\npaths:\n  /users:\n    get:\n      operationId: listUsers\n      tags: [Users]\n      responses: {}\n  /other:\n    get:\n      operationId: listOther\n      tags: [Other]\n      responses: {}\n", ".yaml"},
	} {
		mod, err := parseInput(t, tc.input, tc.ext, nil)
		testutil.NoError(t, err)
		for _, spec := range normalize.Normalize(mod) {
			want := ""
			if spec.Group == "Users" {
				want = "Manage user accounts"
			}
			testutil.Require(t, spec.GroupShort == want, "%s: group %q description = %q, want %q", tc.ext, spec.Group, spec.GroupShort, want)
		}
	}
}
