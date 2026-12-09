package runtime

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProtoPathPattern(t *testing.T) {
	for _, tc := range []struct {
		pattern, value, want string
		invalid              bool
	}{
		{"projects/*/locations/*", "projects/my proj/locations/us-west1", "projects/my%20proj/locations/us-west1", false},
		{"organizations/*/projects/*", "organizations/acme/projects/a?#%", "organizations/acme/projects/a%3F%23%25", false},
		{"objects/**", "objects/a/b", "objects/a/b", false},
		{"objects/**", "objects", "objects", false},
		{"**", "", "", false},
		{"**", "a/b", "a/b", false},
		{"*", "a/b", "", true},
		{"projects/*/locations/*", "projects/a/locations", "", true},
		{"projects/*/locations/*", "folders/a/locations/b", "", true},
		{"projects/*/locations/*", "projects/a/locations/b/extra", "", true},
		{"objects/**", "objects//a", "", true},
		{"objects/**", "/objects/a", "", true},
		{"objects/**", "objects/a/", "", true},
		{"objects/**", "objects/./a", "", true},
		{"objects/**", "objects/a/../b", "", true},
		{"objects/**", "objects/%2e%2e/%2F", "objects/%252e%252e/%252F", false},
		{"a/**/b", "a/x/b", "", true},
	} {
		t.Run(tc.pattern+"/"+tc.value, func(t *testing.T) {
			got, err := pathParamValue(ParamSpec{Name: "name", Flag: "name", PathPattern: tc.pattern}, tc.value)
			if tc.invalid {
				var fault *UsageFault
				if !errors.As(err, &fault) {
					t.Fatalf("expected usage fault, got %v", err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("path = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
	got, err := pathParamValue(ParamSpec{Name: "name"}, "a/b")
	if err != nil || got != "a%2Fb" {
		t.Fatalf("ordinary path = %q, %v", got, err)
	}
}

func TestProtoPathWireAndTraversal(t *testing.T) {
	var requestURI string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestURI = r.RequestURI
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()
	spec := CommandSpec{Method: "GET", PathTpl: "/v1/{name}:get", Params: []ParamSpec{{Name: "name", Flag: "name", In: InPath, GoType: "string", Required: true, PathPattern: "objects/**"}}, Security: &SecurityHint{Public: true}}
	input := OperationInput{Values: map[string]any{"name": "objects/a ?#%/b"}}
	_, err := InvokeOperation(context.Background(), spec, input, OperationOptions{Hostname: server.URL})
	if err != nil || requestURI != "/v1/objects/a%20%3F%23%25/b:get" {
		t.Fatalf("wire = %q, %v", requestURI, err)
	}
	requestURI = ""
	input.Values["name"] = "objects/../secret"
	_, err = InvokeOperation(context.Background(), spec, input, OperationOptions{Hostname: server.URL})
	if err == nil || requestURI != "" || ClassifyError(err).Code != CodeUsage {
		t.Fatalf("traversal = %q, %v", requestURI, err)
	}
	if strings.Contains(ClassifyError(err).Detail, "secret") {
		t.Fatal("path value leaked")
	}
}

func TestSchema24RequiresRegeneration(t *testing.T) {
	if err := AssertSchema(24); err == nil {
		t.Fatal("schema 24 accepted")
	}
}
