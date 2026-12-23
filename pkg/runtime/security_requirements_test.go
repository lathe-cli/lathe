package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/lathe-cli/lathe/pkg/config"

	"github.com/lathe-cli/lathe/internal/testutil"
)

func TestSecurityRequirements_BeforeSend(t *testing.T) {
	const (
		bearerSecret = "bearer-secret-value"
		apiKeySecret = "apikey-secret-value"
		basicSecret  = "basic-secret-value"
	)
	var called bool
	var header http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		header = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(srv.Close)

	orSpec := CommandSpec{
		Group: "Users", Use: "list", Method: "GET", PathTpl: "/users",
		Security: &SecurityHint{Requirements: []SecurityRequirement{
			{Schemes: []SecurityScheme{{Name: "bearerAuth", Type: "http", Scheme: "bearer"}}},
			{Schemes: []SecurityScheme{{Name: "apiKeyAuth", Type: "apiKey", In: "header", Param: "X-API-Key"}}},
		}},
	}
	andSpec := CommandSpec{
		Group: "Audit", Use: "export", Method: "GET", PathTpl: "/audit/export",
		Security: &SecurityHint{Requirements: []SecurityRequirement{{
			Schemes: []SecurityScheme{
				{Name: "bearerAuth", Type: "http", Scheme: "bearer"},
				{Name: "tenantKey", Type: "apiKey", In: "header", Param: "X-Tenant-Key"},
			},
		}}},
	}
	optionalSpec := CommandSpec{
		Group: "Health", Use: "check", Method: "GET", PathTpl: "/health",
		Security: &SecurityHint{
			Public: true,
			Requirements: []SecurityRequirement{
				{},
				{Schemes: []SecurityScheme{{Name: "bearerAuth", Type: "http", Scheme: "bearer"}}},
			},
		},
	}

	store := func(t *testing.T, entry config.HostEntry) {
		t.Helper()
		hosts, err := config.LoadHosts()
		testutil.Require(t, err == nil, "LoadHosts: %v", err)
		hosts.Set(srv.URL, entry)
		testutil.NoError(t, hosts.Save())
	}
	run := func(t *testing.T, spec CommandSpec, args ...string) (string, error) {
		t.Helper()
		called = false
		header = nil
		root := newExecutionRoot("json")
		root.SilenceErrors = true
		root.SilenceUsage = true
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetErr(&out)
		mustBuild(t, root, "demo", []CommandSpec{spec})
		root.SetArgs(append([]string{"--hostname", srv.URL}, args...))
		err := root.Execute()
		if err != nil {
			FormatError(err, "json", &out)
		}
		return out.String(), err
	}

	t.Run("bearer satisfies or", func(t *testing.T) {
		isolateRuntime(t)
		store(t, config.HostEntry{AuthType: "bearer", OAuthToken: bearerSecret})
		out, err := run(t, orSpec, "demo", "users", "list")
		testutil.Require(t, err == nil, "execute: %v\n%s", err, out)
		testutil.Require(t, called, "server was not called")
		testutil.Require(t, header.Get("Authorization") == "Bearer "+bearerSecret, "authorization = %q", header.Get("Authorization"))
	})

	t.Run("apikey satisfies or", func(t *testing.T) {
		isolateRuntime(t)
		store(t, config.HostEntry{AuthType: "apikey", APIKey: apiKeySecret, APIKeyHeader: "x-api-key"})
		out, err := run(t, orSpec, "demo", "users", "list")
		testutil.Require(t, err == nil, "execute: %v\n%s", err, out)
		testutil.Require(t, called, "server was not called")
		testutil.Require(t, header.Get("x-api-key") == apiKeySecret, "api key header = %q", header.Get("x-api-key"))
	})

	t.Run("basic satisfies neither or scheme", func(t *testing.T) {
		isolateRuntime(t)
		store(t, config.HostEntry{AuthType: "basic", BasicUser: "user", BasicPassword: basicSecret})
		out, err := run(t, orSpec, "demo", "users", "list")
		testutil.Require(t, !called, "server was called")
		var le *LatheError
		testutil.Require(t, errors.As(err, &le), "error = %v", err)
		testutil.Require(t, le.Code == CodeNotAuthenticated && le.ExitCode == ExitNotAuthenticated, "error = %+v", le)
		testutil.Require(t, strings.Contains(out, "bearerAuth (http bearer)") && strings.Contains(out, "apiKeyAuth (apiKey header X-API-Key)"), "error json = %s", out)
		testutil.Require(t, !strings.Contains(out, basicSecret), "error json contains secret: %s", out)
	})

	t.Run("and requires both schemes", func(t *testing.T) {
		isolateRuntime(t)
		store(t, config.HostEntry{AuthType: "bearer", OAuthToken: bearerSecret})
		out, err := run(t, andSpec, "demo", "audit", "export")
		testutil.Require(t, !called, "server was called")
		var le *LatheError
		testutil.Require(t, errors.As(err, &le), "error = %v", err)
		testutil.Require(t, le.Code == CodeNotAuthenticated, "code = %s", le.Code)
		testutil.Require(t, strings.Contains(le.Detail, "bearerAuth (http bearer) + tenantKey (apiKey header X-Tenant-Key)"), "detail = %q", le.Detail)
		testutil.Require(t, !strings.Contains(out, bearerSecret), "error json contains secret: %s", out)
	})

	t.Run("request parameters can supply schemes", func(t *testing.T) {
		isolateRuntime(t)
		store(t, config.HostEntry{AuthType: "bearer", OAuthToken: bearerSecret})
		withHeader := andSpec
		withHeader.Params = []ParamSpec{{Name: "X-Tenant-Key", Flag: "x-tenant-key", In: InHeader, GoType: "string"}}
		out, err := run(t, withHeader, "demo", "audit", "export", "--x-tenant-key", "tenant")
		testutil.Require(t, err == nil && called, "execute: %v\n%s", err, out)
		testutil.Require(t, header.Get("X-Tenant-Key") == "tenant", "tenant header = %q", header.Get("X-Tenant-Key"))

		querySpec := CommandSpec{
			Group: "Users", Use: "list", Method: "GET", PathTpl: "/users",
			Params: []ParamSpec{{Name: "api_key", Flag: "api-key", In: InQuery, GoType: "string"}},
			Security: &SecurityHint{Requirements: []SecurityRequirement{
				{Schemes: []SecurityScheme{{Name: "queryKey", Type: "apiKey", In: "query", Param: "api_key"}}},
			}},
		}
		_, err = run(t, querySpec, "demo", "users", "list")
		testutil.Require(t, !called && err != nil, "missing query key was sent")
		out, err = run(t, querySpec, "demo", "users", "list", "--api-key", "k")
		testutil.Require(t, err == nil && called, "execute: %v\n%s", err, out)
	})

	t.Run("apikey in authorization header satisfies bearer", func(t *testing.T) {
		isolateRuntime(t)
		store(t, config.HostEntry{AuthType: "apikey", APIKey: "token " + apiKeySecret, APIKeyHeader: "Authorization"})
		bearerOnly := orSpec
		bearerOnly.Security = &SecurityHint{Requirements: orSpec.Security.Requirements[:1]}
		out, err := run(t, bearerOnly, "demo", "users", "list")
		testutil.Require(t, err == nil && called, "execute: %v\n%s", err, out)
		testutil.Require(t, header.Get("Authorization") == "token "+apiKeySecret, "authorization = %q", header.Get("Authorization"))
	})

	t.Run("anonymous alternative needs no host", func(t *testing.T) {
		isolateRuntime(t)
		out, err := run(t, optionalSpec, "demo", "health", "check")
		testutil.Require(t, err == nil, "execute: %v\n%s", err, out)
		testutil.Require(t, called, "server was not called")
		testutil.Require(t, header.Get("Authorization") == "", "authorization = %q", header.Get("Authorization"))
	})

	t.Run("workflow step uses the same check", func(t *testing.T) {
		isolateRuntime(t)
		store(t, config.HostEntry{AuthType: "bearer", OAuthToken: bearerSecret})
		called = false
		root := newWorkflowRoot(io.Discard)
		root.SilenceErrors = true
		root.SilenceUsage = true
		testutil.NoError(t, BuildWorkflows(root, []WorkflowSpec{{
			Use:   "export-audit",
			Steps: []WorkflowStepSpec{{ID: "export", Operation: andSpec}},
		}}))
		root.SetArgs([]string{"--hostname", srv.URL, "export-audit"})
		err := root.Execute()
		testutil.Require(t, !called, "server was called")
		var le *LatheError
		testutil.Require(t, errors.As(err, &le) && le.Code == CodeNotAuthenticated, "error = %v", err)
		testutil.Require(t, strings.Contains(le.Detail, "tenantKey"), "detail = %q", le.Detail)
	})
}

func TestAnonymousOperationAuth(t *testing.T) {
	isolateRuntime(t)
	var authCalls atomic.Int32
	var anonymousCalls atomic.Int32
	var refreshCalls atomic.Int32
	secret := "fixture"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/refresh" {
			refreshCalls.Add(1)
			http.Error(w, "unexpected refresh", http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/target" {
			authCalls.Add(1)
			if r.Header.Get("X-API-Key") != secret {
				t.Error("missing API credential for authenticated operation")
			}
			_, _ = io.WriteString(w, `{}`)
			return
		}
		anonymousCalls.Add(1)
		if r.Header.Get("X-API-Key") != "" || r.Header.Get("Authorization") != "" {
			t.Error("anonymous operation received stored API credential")
		}
		switch r.URL.Path {
		case "/lookup":
			_, _ = io.WriteString(w, `[{"name":"one","id":"one"}]`)
		case "/schema":
			_, _ = io.WriteString(w, `{"schema":{"type":"object"}}`)
		case "/unauthorized":
			w.WriteHeader(http.StatusUnauthorized)
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	t.Cleanup(server.Close)

	manifest := *config.Active()
	manifest.Auth.Login = &config.AuthLogin{RefreshPath: "/refresh"}
	config.Bind(&manifest)
	hosts, err := config.LoadHosts()
	testutil.NoError(t, err)
	store := func(entry config.HostEntry) {
		hosts.Set(server.URL, entry)
		testutil.NoError(t, hosts.Save())
	}
	store(config.HostEntry{AuthType: "apikey", APIKey: secret})

	required := &SecurityHint{Requirements: []SecurityRequirement{{Schemes: []SecurityScheme{{Type: "apiKey", In: "header", Param: "X-API-Key"}}}}}
	anonymous := &SecurityHint{Public: true}
	optional := &SecurityHint{Public: true, Requirements: append([]SecurityRequirement{{}}, required.Requirements...)}
	run := func(t *testing.T, spec CommandSpec, args ...string) []byte {
		t.Helper()
		root := newExecutionRoot("json")
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetErr(io.Discard)
		root.SilenceErrors = true
		root.SilenceUsage = true
		mustBuild(t, root, "demo", []CommandSpec{spec})
		root.SetArgs(append([]string{"demo", strings.ToLower(spec.Group), spec.Use, "--hostname", server.URL}, args...))
		testutil.NoError(t, root.Execute())
		return out.Bytes()
	}

	t.Run("declared anonymous operation", func(t *testing.T) {
		for _, hint := range []*SecurityHint{anonymous, {Public: true, Requirements: []SecurityRequirement{{}}}} {
			spec := CommandSpec{Group: "Health", Use: "check", Method: "GET", PathTpl: "/public", Security: hint}
			var preview DryRunRequest
			testutil.NoError(t, json.Unmarshal(run(t, spec, "--dry-run"), &preview))
			if preview.Headers["X-API-Key"] != "" {
				t.Error("preview contains implicit API credential")
			}
			run(t, spec)
		}
	})

	t.Run("optional and required authentication", func(t *testing.T) {
		for _, hint := range []*SecurityHint{optional, required, nil} {
			run(t, CommandSpec{Group: "Health", Use: "check", Method: "GET", PathTpl: "/target", Security: hint})
		}
	})

	t.Run("public workflow step", func(t *testing.T) {
		root := newWorkflowRoot(io.Discard)
		root.SilenceErrors = true
		root.SilenceUsage = true
		testutil.NoError(t, BuildWorkflows(root, []WorkflowSpec{{
			Use: "check", Steps: []WorkflowStepSpec{{ID: "public", Operation: CommandSpec{Method: "GET", PathTpl: "/public", Security: anonymous}}},
		}}))
		root.SetArgs([]string{"--hostname", server.URL, "check"})
		testutil.NoError(t, root.Execute())
	})

	t.Run("public lookup and schema request from authenticated operation", func(t *testing.T) {
		opts := OperationOptions{Hostname: server.URL, Client: ClientOptions{Auth: APIKeyAuth{Key: secret}}}
		lookup := CommandSpec{OperationID: "list", Method: "GET", PathTpl: "/lookup", Security: anonymous}
		target := CommandSpec{OperationID: "write", Method: "POST", PathTpl: "/target", Security: required,
			Params: []ParamSpec{{Name: "id", Flag: "id", In: InQuery, GoType: "string", Resolve: &ResolutionSpec{
				Operation: lookup, Lookup: Lookup{OperationID: "list", MatchField: "name", ValueField: "id"},
			}}},
			RequestBody: &RequestBody{MediaType: "application/json", RuntimeSchema: &RuntimeSchemaSpec{
				Operation: CommandSpec{Method: "GET", PathTpl: "/schema", Security: anonymous}, ResponsePath: "schema",
			}},
		}
		_, err := InvokeOperation(t.Context(), target, OperationInput{Values: map[string]any{"id": "name:one"}, HasFile: true, FileBody: []byte(`{}`)}, opts)
		testutil.NoError(t, err)
	})

	t.Run("anonymous operation never refreshes authentication", func(t *testing.T) {
		store(config.HostEntry{AuthType: "bearer", OAuthToken: secret, OAuthRefreshToken: secret, OAuthExpiresAt: 1})
		run(t, CommandSpec{Group: "Health", Use: "check", Method: "GET", PathTpl: "/public", Security: anonymous})

		opts := OperationOptions{Hostname: server.URL, Client: ClientOptions{Auth: BearerAuth{Token: secret},
			RefreshAuth: func(context.Context) (Authenticator, error) {
				refreshCalls.Add(1)
				return BearerAuth{Token: secret}, nil
			},
		}}
		_, err := InvokeOperation(t.Context(), CommandSpec{Method: "GET", PathTpl: "/unauthorized", Security: anonymous}, OperationInput{}, opts)
		testutil.Require(t, err != nil, "an unauthorized response must fail")
	})
	testutil.Check(t, authCalls.Load() == 4, "authenticated requests = %d", authCalls.Load())
	testutil.Check(t, anonymousCalls.Load() == 7, "anonymous requests = %d", anonymousCalls.Load())
	testutil.Check(t, refreshCalls.Load() == 0, "OAuth refresh requests = %d", refreshCalls.Load())
}
