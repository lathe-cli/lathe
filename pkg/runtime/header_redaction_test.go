package runtime

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSensitiveHeaderRedactionOnErrorsAndDryRun(t *testing.T) {
	cases := []struct {
		name       string
		headerName string
		param      ParamSpec
		security   *SecurityHint
		secret     string
	}{
		{
			name:       "password format header",
			headerName: "X-Passcode",
			param: ParamSpec{
				Name:   "X-Passcode",
				Flag:   "passcode",
				In:     InHeader,
				GoType: "string",
				Format: "password",
			},
			secret: "FAKE_PASSCODE_9182",
		},
		{
			name:       "custom pin password format header",
			headerName: "X-Custom-Pin",
			param: ParamSpec{
				Name:   "X-Custom-Pin",
				Flag:   "custom-pin",
				In:     InHeader,
				GoType: "string",
				Format: "password",
			},
			secret: "FAKE_PIN_7731",
		},
		{
			name:       "apiKey header security scheme",
			headerName: "X-Session-Id",
			param: ParamSpec{
				Name:   "X-Session-Id",
				Flag:   "session-id",
				In:     InHeader,
				GoType: "string",
			},
			security: &SecurityHint{
				Requirements: []SecurityRequirement{{
					Schemes: []SecurityScheme{{
						Name:  "sessionAuth",
						Type:  "apiKey",
						In:    "header",
						Param: "x-session-id",
					}},
				}},
			},
			secret: "FAKE_SESSION_4410",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			publicHeader := ParamSpec{
				Name:   "X-Request-Id",
				Flag:   "request-id",
				In:     InHeader,
				GoType: "string",
			}
			publicValue := "req-public-123"
			params := []ParamSpec{tc.param, publicHeader}
			input := OperationInput{
				Values: map[string]any{
					boundParamKey(tc.param):     tc.secret,
					boundParamKey(publicHeader): publicValue,
				},
				Changed: map[string]bool{
					boundParamKey(tc.param):     true,
					boundParamKey(publicHeader): true,
				},
			}

			for _, status := range []int{http.StatusBadRequest, http.StatusInternalServerError} {
				t.Run(fmt.Sprintf("http-%d", status), func(t *testing.T) {
					server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						if r.Header.Get(tc.headerName) != tc.secret {
							t.Errorf("header %s = %q, want %q", tc.headerName, r.Header.Get(tc.headerName), tc.secret)
						}
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(status)
						_, _ = fmt.Fprintf(w, `{"message":%q}`, "rejected "+tc.secret+" for "+publicValue)
					}))
					defer server.Close()

					spec := CommandSpec{
						Method:   "GET",
						PathTpl:  "/items",
						Params:   params,
						Security: tc.security,
					}
					_, err := InvokeOperation(t.Context(), spec, input, OperationOptions{
						Hostname: server.URL,
						Client:   ClientOptions{MaxRetries: -1},
					})
					if err == nil {
						t.Fatalf("expected HTTP %d error", status)
					}
					classified := ClassifyError(err)
					if strings.Contains(classified.Detail, tc.secret) {
						t.Fatalf("sensitive header leaked in HTTP %d detail: %q", status, classified.Detail)
					}
					if !strings.Contains(classified.Detail, "***") {
						t.Fatalf("expected redacted marker in HTTP %d detail: %q", status, classified.Detail)
					}
					if !strings.Contains(classified.Detail, publicValue) {
						t.Fatalf("public header value was over-redacted in HTTP %d detail: %q", status, classified.Detail)
					}
				})
			}

			t.Run("sse-error-event", func(t *testing.T) {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Header.Get(tc.headerName) != tc.secret {
						t.Errorf("header %s = %q, want %q", tc.headerName, r.Header.Get(tc.headerName), tc.secret)
					}
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = fmt.Fprintf(w, "event: failed\ndata: {\"message\":%q}\n\n", "stream denied "+tc.secret+" for "+publicValue)
				}))
				defer server.Close()

				spec := CommandSpec{
					Method:   "GET",
					PathTpl:  "/events",
					Params:   params,
					Security: tc.security,
					Output: OutputHints{
						Streaming: &StreamingHint{
							Strategy: "sse",
							Policy: &StreamPolicy{
								DataFormat: "json",
								Collect:    &StreamCollectHint{ErrorEvents: []string{"failed"}},
							},
						},
					},
				}
				_, err := InvokeOperation(t.Context(), spec, input, OperationOptions{Hostname: server.URL})
				if err == nil {
					t.Fatal("expected SSE stream error")
				}
				classified := ClassifyError(err)
				if strings.Contains(classified.Detail, tc.secret) {
					t.Fatalf("sensitive header leaked in SSE error detail: %q", classified.Detail)
				}
				if !strings.Contains(classified.Detail, "***") {
					t.Fatalf("expected redacted marker in SSE error detail: %q", classified.Detail)
				}
				if !strings.Contains(classified.Detail, publicValue) {
					t.Fatalf("public header value was over-redacted in SSE error detail: %q", classified.Detail)
				}
			})

			t.Run("error-path-200", func(t *testing.T) {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Header.Get(tc.headerName) != tc.secret {
						t.Errorf("header %s = %q, want %q", tc.headerName, r.Header.Get(tc.headerName), tc.secret)
					}
					w.Header().Set("Content-Type", "application/json")
					_, _ = fmt.Fprintf(w, `{"errors":[{"message":%q}]}`, "denied "+tc.secret+" for "+publicValue)
				}))
				defer server.Close()

				spec := CommandSpec{
					Method:   "POST",
					PathTpl:  "/graphql",
					Params:   params,
					Security: tc.security,
					Output:   OutputHints{ErrorPath: "errors"},
				}
				_, err := InvokeOperation(t.Context(), spec, input, OperationOptions{Hostname: server.URL})
				if err == nil {
					t.Fatal("expected HTTP 200 error path failure")
				}
				classified := ClassifyError(err)
				if strings.Contains(classified.Detail, tc.secret) {
					t.Fatalf("sensitive header leaked in error path detail: %q", classified.Detail)
				}
				if !strings.Contains(classified.Detail, "***") {
					t.Fatalf("expected redacted marker in error path detail: %q", classified.Detail)
				}
				if !strings.Contains(classified.Detail, publicValue) {
					t.Fatalf("public header value was over-redacted in error path detail: %q", classified.Detail)
				}
			})

			t.Run("dry-run", func(t *testing.T) {
				spec := CommandSpec{
					Method:   "GET",
					PathTpl:  "/items",
					Params:   params,
					Security: tc.security,
				}
				res, err := InvokeOperation(t.Context(), spec, input, OperationOptions{
					Hostname: "http://127.0.0.1:1",
					DryRun:   true,
				})
				if err != nil {
					t.Fatalf("dry-run failed: %v", err)
				}
				if res.DryRun == nil {
					t.Fatal("expected dry-run request")
				}
				canonical := http.CanonicalHeaderKey(tc.headerName)
				if got := res.DryRun.Headers[canonical]; got != "***" {
					t.Fatalf("dry-run header %s = %q, want ***", canonical, got)
				}
				if got := res.DryRun.Headers["X-Request-Id"]; got != publicValue {
					t.Fatalf("dry-run public header X-Request-Id = %q, want %q", got, publicValue)
				}
			})
		})
	}
}
