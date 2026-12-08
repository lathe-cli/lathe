package runtime

import (
	"encoding/base64"
	"fmt"
	"github.com/lathe-cli/lathe/pkg/config"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestHardeningCredentialSubvalues(t *testing.T) {
	for _, tc := range []struct{ name, location, value, secret string }{
		{"session", InCookie, "FAKE_COOKIE_SECRET", "FAKE_COOKIE_SECRET"},
		{"session", InCookie, "FAKE+COOKIE/SECRET=", "FAKE+COOKIE/SECRET="},
		{"Proxy-Authorization", InHeader, "Bearer FAKE_PROXY_BEARER", "FAKE_PROXY_BEARER"},
		{"Proxy-Authorization", InHeader, "Basic " + base64.StdEncoding.EncodeToString([]byte("user:FAKE_PROXY_PASSWORD")), "FAKE_PROXY_PASSWORD"},
	} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/%s/%t", tc.location, tc.secret, stream), func(t *testing.T) {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if tc.location == InCookie {
						cookie, err := r.Cookie(tc.name)
						if err != nil {
							t.Error(err)
							return
						}
						decoded, err := url.QueryUnescape(cookie.Value)
						if err != nil || decoded != tc.secret {
							t.Error("cookie changed during request encoding")
						}
					} else if r.Header.Get(tc.name) != tc.value {
						t.Error("credential header changed during request encoding")
					}
					if stream {
						w.Header().Set("Content-Type", "text/event-stream")
						_, _ = fmt.Fprintf(w, "event: failed\ndata: {\"message\":%q}\n\n", "denied "+tc.secret)
					} else {
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(400)
						_, _ = fmt.Fprintf(w, `{"message":%q}`, "denied "+tc.secret)
					}
				}))
				defer server.Close()
				spec := CommandSpec{Method: "GET", PathTpl: "/", Params: []ParamSpec{{Name: tc.name, Flag: "credential", In: tc.location, GoType: "string", Format: "password"}}}
				if stream {
					spec.Output.Streaming = &StreamingHint{Strategy: "sse", Policy: &StreamPolicy{DataFormat: "json", Collect: &StreamCollectHint{ErrorEvents: []string{"failed"}}}}
				}
				_, err := InvokeOperation(t.Context(), spec, OperationInput{Values: map[string]any{tc.location + ":" + tc.name: tc.value}}, OperationOptions{Hostname: server.URL})
				if err == nil {
					t.Fatal("API error was lost")
				}
				classified := ClassifyError(err)
				if strings.Contains(classified.Detail, tc.secret) || !strings.Contains(classified.Detail, "***") {
					t.Fatalf("credential subvalue was not redacted: %q", classified.Detail)
				}
			})
		}
	}
}

func TestHardeningRefreshStoredDeploymentPath(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/deployment/refresh" {
			t.Errorf("refresh path: %s", r.URL.Path)
		}
		_, _ = io.WriteString(w, `{"access_token":"new","refresh_token":"new-refresh"}`)
	}))
	defer server.Close()
	config.Bind(&config.Manifest{CLI: config.CLIInfo{Name: "hardening", ConfigDirEnv: "HARDENING_CONFIG"}, Auth: config.AuthInfo{Login: &config.AuthLogin{RefreshPath: "/refresh"}}})
	t.Setenv("HARDENING_CONFIG", t.TempDir())
	hostname := server.URL + "/deployment"
	entry := config.HostEntry{AuthType: "bearer", OAuthToken: "old", OAuthRefreshToken: "old-refresh"}
	hosts, err := config.LoadHosts()
	if err != nil {
		t.Fatal(err)
	}
	hosts.Set(hostname, entry)
	if err := hosts.Save(); err != nil {
		t.Fatal(err)
	}
	updated, err := refreshHostAuth(t.Context(), hostname, entry, ClientOptions{})
	if err != nil || calls != 1 || updated.OAuthToken != "new" {
		t.Fatalf("stored deployment refresh: calls=%d err=%v", calls, err)
	}
}
