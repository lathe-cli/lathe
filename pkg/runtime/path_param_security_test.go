package runtime

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lathe-cli/lathe/internal/testutil"
)

func TestPathParamValueRejectsEmptyAndDotSegments(t *testing.T) {
	styles := []struct {
		name    string
		style   string
		explode bool
	}{
		{name: "default", style: "", explode: false},
		{name: "simple", style: "simple", explode: false},
		{name: "label", style: "label", explode: false},
		{name: "label-explode", style: "label", explode: true},
		{name: "matrix", style: "matrix", explode: false},
		{name: "matrix-explode", style: "matrix", explode: true},
	}
	badValues := []struct {
		name   string
		goType string
		value  any
	}{
		{name: "empty scalar", goType: "string", value: ""},
		{name: "dot scalar", goType: "string", value: "."},
		{name: "dotdot scalar", goType: "string", value: ".."},
		{name: "empty string slice", goType: "[]string", value: []string{}},
		{name: "empty int slice", goType: "[]int64", value: []int64{}},
		{name: "slice with empty item", goType: "[]string", value: []string{""}},
		{name: "slice with two empty items", goType: "[]string", value: []string{"", ""}},
		{name: "slice with trailing empty item", goType: "[]string", value: []string{"secret-value", ""}},
		{name: "slice with dot item", goType: "[]string", value: []string{"."}},
		{name: "slice with trailing dot item", goType: "[]string", value: []string{"secret-value", "."}},
		{name: "slice with dotdot item", goType: "[]string", value: []string{".."}},
		{name: "slice with trailing dotdot item", goType: "[]string", value: []string{"secret-value", ".."}},
	}

	for _, st := range styles {
		for _, tc := range badValues {
			t.Run(st.name+"/"+tc.name, func(t *testing.T) {
				param := ParamSpec{
					Name:     "id",
					Flag:     "id",
					In:       InPath,
					GoType:   tc.goType,
					Required: true,
					Style:    st.style,
					Explode:  st.explode,
				}
				_, err := pathParamValue(param, tc.value)
				testutil.Require(t, err != nil, "expected error for %s %#v", st.name, tc.value)
				var fault *UsageFault
				testutil.Require(t, errors.As(err, &fault), "expected UsageFault, got %T (%v)", err, err)
				classified := ClassifyError(err)
				testutil.Check(t, classified.Code == CodeUsage, "code = %q, want %q", classified.Code, CodeUsage)
				testutil.Check(t, classified.ExitCode == ExitUsage, "exit = %d, want %d", classified.ExitCode, ExitUsage)
				testutil.Check(t, !strings.Contains(classified.Detail, "secret-value"), "detail leaked input: %q", classified.Detail)
				testutil.Check(t, strings.Contains(classified.Detail, "--id"), "detail missing flag name: %q", classified.Detail)
			})
		}
	}
}

func TestPathParamValueAllowsDottedFilenames(t *testing.T) {
	cases := []struct {
		name  string
		param ParamSpec
		value any
		want  string
	}{
		{
			name:  "simple version string",
			param: ParamSpec{Name: "id", Flag: "id", In: InPath, GoType: "string", Required: true},
			value: "v1.2",
			want:  "v1.2",
		},
		{
			name:  "simple leading dot name",
			param: ParamSpec{Name: "id", Flag: "id", In: InPath, GoType: "string", Required: true},
			value: ".well-known",
			want:  ".well-known",
		},
		{
			name:  "simple interior double dot",
			param: ParamSpec{Name: "id", Flag: "id", In: InPath, GoType: "string", Required: true},
			value: "a..b",
			want:  "a..b",
		},
		{
			name:  "label dotted filenames",
			param: ParamSpec{Name: "id", Flag: "id", In: InPath, GoType: "[]string", Required: true, Style: "label"},
			value: []string{"v1.2", ".well-known"},
			want:  ".v1.2,.well-known",
		},
		{
			name:  "label explode dotted filenames",
			param: ParamSpec{Name: "id", Flag: "id", In: InPath, GoType: "[]string", Required: true, Style: "label", Explode: true},
			value: []string{"v1.2", ".well-known"},
			want:  ".v1.2..well-known",
		},
		{
			name:  "matrix dotted filenames",
			param: ParamSpec{Name: "id", Flag: "id", In: InPath, GoType: "[]string", Required: true, Style: "matrix"},
			value: []string{"v1.2", ".well-known"},
			want:  ";id=v1.2,.well-known",
		},
		{
			name:  "matrix explode dotted filenames",
			param: ParamSpec{Name: "id", Flag: "id", In: InPath, GoType: "[]string", Required: true, Style: "matrix", Explode: true},
			value: []string{"v1.2", ".well-known"},
			want:  ";id=v1.2;id=.well-known",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := pathParamValue(tc.param, tc.value)
			testutil.Require(t, err == nil, "unexpected error: %v", err)
			testutil.Check(t, got == tc.want, "got = %q, want %q", got, tc.want)
		})
	}
}

func TestInvokeOperationRejectsOrdinaryPathTraversalWithBasePath(t *testing.T) {
	var requests []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.RequestURI)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	baseHost := srv.URL + "/v1/tenant"

	rejectCases := []struct {
		name    string
		pathTpl string
		param   ParamSpec
		input   OperationInput
		dryRun  bool
	}{
		{
			name:    "nested empty string",
			pathTpl: "/items/{id}",
			param:   ParamSpec{Name: "id", Flag: "id", In: InPath, GoType: "string", Required: true},
			input:   OperationInput{Values: map[string]any{"id": ""}},
		},
		{
			name:    "nested dot",
			pathTpl: "/items/{id}",
			param:   ParamSpec{Name: "id", Flag: "id", In: InPath, GoType: "string", Required: true},
			input:   OperationInput{Values: map[string]any{"id": "."}},
		},
		{
			name:    "nested dotdot",
			pathTpl: "/items/{id}",
			param:   ParamSpec{Name: "id", Flag: "id", In: InPath, GoType: "string", Required: true},
			input:   OperationInput{Values: map[string]any{"id": ".."}},
		},
		{
			name:    "root dotdot escaping base path",
			pathTpl: "/{id}",
			param:   ParamSpec{Name: "id", Flag: "id", In: InPath, GoType: "string", Required: true},
			input:   OperationInput{Values: map[string]any{"id": ".."}},
		},
		{
			name:    "dry run dotdot",
			pathTpl: "/items/{id}",
			param:   ParamSpec{Name: "id", Flag: "id", In: InPath, GoType: "string", Required: true},
			input:   OperationInput{Values: map[string]any{"id": ".."}},
			dryRun:  true,
		},
		{
			name:    "array containing dotdot",
			pathTpl: "/items/{id}",
			param:   ParamSpec{Name: "id", Flag: "id", In: InPath, GoType: "[]string", Required: true},
			input:   OperationInput{Values: map[string]any{"id": []string{"ok", ".."}}},
		},
		{
			name:    "label dot creating dotdot",
			pathTpl: "/{id}",
			param:   ParamSpec{Name: "id", Flag: "id", In: InPath, GoType: "string", Required: true, Style: "label"},
			input:   OperationInput{Values: map[string]any{"id": "."}},
		},
		{
			name:    "label explode empty pair creating dotdot",
			pathTpl: "/{id}",
			param:   ParamSpec{Name: "id", Flag: "id", In: InPath, GoType: "[]string", Required: true, Style: "label", Explode: true},
			input:   OperationInput{Values: map[string]any{"id": []string{"", ""}}},
		},
		{
			name:    "matrix array with empty element",
			pathTpl: "/items/{id}",
			param:   ParamSpec{Name: "id", Flag: "id", In: InPath, GoType: "[]string", Required: true, Style: "matrix"},
			input:   OperationInput{Values: map[string]any{"id": []string{"ok", ""}}},
		},
		{
			name:    "required changed without value",
			pathTpl: "/items/{id}",
			param:   ParamSpec{Name: "id", Flag: "id", In: InPath, GoType: "string", Required: true},
			input:   OperationInput{Changed: map[string]bool{"id": true}, Values: map[string]any{}},
		},
	}

	for _, tc := range rejectCases {
		t.Run("reject/"+tc.name, func(t *testing.T) {
			before := len(requests)
			spec := CommandSpec{
				Method:   "GET",
				PathTpl:  tc.pathTpl,
				Params:   []ParamSpec{tc.param},
				Security: &SecurityHint{Public: true},
			}
			_, err := InvokeOperation(context.Background(), spec, tc.input, OperationOptions{
				Hostname: baseHost,
				DryRun:   tc.dryRun,
			})
			testutil.Require(t, err != nil, "expected error, requests=%v", requests[before:])
			testutil.Require(t, len(requests) == before, "unexpected HTTP requests sent: %v", requests[before:])
			classified := ClassifyError(err)
			testutil.Check(t, classified.Code == CodeUsage, "code = %q, want %q", classified.Code, CodeUsage)
			testutil.Check(t, classified.ExitCode == ExitUsage, "exit = %d, want %d", classified.ExitCode, ExitUsage)
		})
	}

	allowCases := []struct {
		name string
		id   string
		want string
	}{
		{name: "dotted version", id: "v1.2", want: "GET /v1/tenant/items/v1.2"},
		{name: "well-known", id: ".well-known", want: "GET /v1/tenant/items/.well-known"},
	}
	for _, tc := range allowCases {
		t.Run("allow/"+tc.name, func(t *testing.T) {
			before := len(requests)
			spec := CommandSpec{
				Method:   "GET",
				PathTpl:  "/items/{id}",
				Params:   []ParamSpec{{Name: "id", Flag: "id", In: InPath, GoType: "string", Required: true}},
				Security: &SecurityHint{Public: true},
			}
			_, err := InvokeOperation(context.Background(), spec, OperationInput{Values: map[string]any{"id": tc.id}}, OperationOptions{Hostname: baseHost})
			testutil.Require(t, err == nil, "unexpected error: %v", err)
			testutil.Require(t, len(requests) == before+1, "request count = %d, want %d", len(requests)-before, 1)
			testutil.Check(t, requests[before] == tc.want, "request = %q, want %q", requests[before], tc.want)
		})
	}
}

func TestBuildRejectsEmptyAndDotPathFlagsBeforeRequest(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	specs := []CommandSpec{{
		Group:   "Items",
		Use:     "get",
		Method:  "GET",
		PathTpl: "/items/{id}",
		Params: []ParamSpec{
			{Name: "id", Flag: "id", In: InPath, GoType: "string", Required: true},
		},
		Security: &SecurityHint{Public: true},
	}}

	for _, value := range []string{"", ".", ".."} {
		t.Run("flag="+value, func(t *testing.T) {
			le := executeCommandError(t, specs, "--hostname", srv.URL+"/v1/tenant", "demo", "items", "get", "--id", value)
			testutil.Require(t, hits == 0, "server received %d requests", hits)
			testutil.Check(t, le.Code == CodeUsage, "code = %q, want %q", le.Code, CodeUsage)
			testutil.Check(t, le.ExitCode == ExitUsage, "exit = %d, want %d", le.ExitCode, ExitUsage)
			testutil.Check(t, strings.Contains(le.Detail, "--id"), "detail = %q", le.Detail)
		})
	}
}
