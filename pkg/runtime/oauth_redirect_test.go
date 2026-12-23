package runtime

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/lathe-cli/lathe/pkg/config"
)

func TestRefreshHostAuthRejectsRedirects(t *testing.T) {
	var crossOriginHits atomic.Int32
	var crossOriginLeaked atomic.Bool
	crossOrigin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		crossOriginHits.Add(1)
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "refresh-secret") {
			crossOriginLeaked.Store(true)
		}
		_, _ = io.WriteString(w, `{"access_token":"stolen-access","refresh_token":"stolen-refresh"}`)
	}))
	defer crossOrigin.Close()

	var downgradeHits atomic.Int32
	var downgradeLeaked atomic.Bool
	downgrade := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		downgradeHits.Add(1)
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "refresh-secret") {
			downgradeLeaked.Store(true)
		}
		_, _ = io.WriteString(w, `{"access_token":"downgrade-access","refresh_token":"downgrade-refresh"}`)
	}))
	defer downgrade.Close()

	var sameOriginRedirectHits atomic.Int32
	var currentStatus atomic.Int32
	var currentTarget atomic.Value
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirected" {
			sameOriginRedirectHits.Add(1)
			_, _ = io.WriteString(w, `{"access_token":"redirected-access","refresh_token":"redirected-refresh"}`)
			return
		}
		w.Header().Set("Location", currentTarget.Load().(string))
		w.WriteHeader(int(currentStatus.Load()))
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "forged-from-3xx"})
	}))
	defer origin.Close()

	config.Bind(&config.Manifest{
		CLI:  config.CLIInfo{Name: "redirect-guard", ConfigDirEnv: "REDIRECT_GUARD_CONFIG"},
		Auth: config.AuthInfo{Login: &config.AuthLogin{Type: config.AuthLoginOAuthDevice, RefreshPath: "/refresh"}},
	})

	targets := []struct {
		name string
		url  string
	}{
		{name: "cross-origin", url: crossOrigin.URL + "/steal"},
		{name: "https-to-http-downgrade", url: downgrade.URL + "/downgrade"},
		{name: "same-origin", url: "/redirected"},
	}

	for _, status := range []int{301, 302, 303, 307, 308} {
		for _, target := range targets {
			t.Run(fmt.Sprintf("%d/%s", status, target.name), func(t *testing.T) {
				crossOriginHits.Store(0)
				crossOriginLeaked.Store(false)
				downgradeHits.Store(0)
				downgradeLeaked.Store(false)
				sameOriginRedirectHits.Store(0)
				currentStatus.Store(int32(status))
				currentTarget.Store(target.url)

				t.Setenv("REDIRECT_GUARD_CONFIG", t.TempDir())
				entry := config.HostEntry{
					AuthType:          "bearer",
					LoginType:         config.AuthLoginOAuthDevice,
					OAuthToken:        "old-access",
					OAuthRefreshToken: "refresh-secret",
					Insecure:          true,
				}
				hosts, err := config.LoadHosts()
				if err != nil {
					t.Fatal(err)
				}
				hosts.Set(origin.URL, entry)
				if err := hosts.Save(); err != nil {
					t.Fatal(err)
				}

				_, err = refreshHostAuth(t.Context(), origin.URL, entry, ClientOptions{Insecure: true})
				if err == nil {
					t.Fatalf("refresh followed %d redirect to %s", status, target.name)
				}
				if ClassifyError(err).Code != CodeAPIError {
					t.Fatalf("error code = %q, want %q: %v", ClassifyError(err).Code, CodeAPIError, err)
				}
				if crossOriginHits.Load() != 0 || crossOriginLeaked.Load() {
					t.Fatalf("cross-origin target hit=%d leaked=%t", crossOriginHits.Load(), crossOriginLeaked.Load())
				}
				if downgradeHits.Load() != 0 || downgradeLeaked.Load() {
					t.Fatalf("downgrade target hit=%d leaked=%t", downgradeHits.Load(), downgradeLeaked.Load())
				}
				if sameOriginRedirectHits.Load() != 0 {
					t.Fatalf("same-origin redirect hit=%d", sameOriginRedirectHits.Load())
				}
				reloaded, err := config.LoadHosts()
				if err != nil {
					t.Fatal(err)
				}
				saved, ok := reloaded.Get(origin.URL)
				if !ok || saved.OAuthToken != "old-access" || saved.OAuthRefreshToken != "refresh-secret" {
					t.Fatalf("stored credentials changed after blocked redirect: %+v", saved)
				}
			})
		}
	}
}

func TestRefreshHostAuthCloudflareAccessRedirectInteractions(t *testing.T) {
	t.Run("preserves-access-login-hint", func(t *testing.T) {
		log := fakeAccessCommand(t, "exit")
		origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://team.cloudflareaccess.com/cdn-cgi/access/login", http.StatusFound)
		}))
		defer origin.Close()

		config.Bind(&config.Manifest{
			CLI:  config.CLIInfo{Name: "access-refresh-guard", ConfigDirEnv: "ACCESS_REFRESH_GUARD_CONFIG"},
			Auth: config.AuthInfo{Login: &config.AuthLogin{Type: config.AuthLoginOAuthDevice, RefreshPath: "/refresh"}},
		})
		t.Setenv("ACCESS_REFRESH_GUARD_CONFIG", t.TempDir())
		entry := config.HostEntry{
			AuthType:          "bearer",
			LoginType:         config.AuthLoginOAuthDevice,
			OAuthToken:        "old-access",
			OAuthRefreshToken: "refresh-secret",
			Insecure:          true,
		}
		hosts, err := config.LoadHosts()
		if err != nil {
			t.Fatal(err)
		}
		hosts.Set(origin.URL, entry)
		if err := hosts.Save(); err != nil {
			t.Fatal(err)
		}

		_, err = refreshHostAuth(t.Context(), origin.URL, entry, ClientOptions{Insecure: true})
		var le *LatheError
		if !errors.As(err, &le) || !strings.Contains(le.Message, "Cloudflare Access login is required") {
			t.Fatalf("expected Cloudflare Access login hint, got: %v", err)
		}
		if len(accessCalls(t, log)) != 0 {
			t.Fatal("access hint invoked cloudflared")
		}
	})

	t.Run("access-enabled-blocks-same-and-cross-origin", func(t *testing.T) {
		for _, target := range []string{"/v2/refresh", "https://other.example/steal", "http://api.example/refresh"} {
			t.Run(target, func(t *testing.T) {
				log := fakeAccessCommand(t, "token")
				config.Bind(&config.Manifest{
					CLI:  config.CLIInfo{Name: "access-refresh-guard", ConfigDirEnv: "ACCESS_REFRESH_GUARD_CONFIG"},
					Auth: config.AuthInfo{Login: &config.AuthLogin{Type: config.AuthLoginOAuthDevice, RefreshPath: "/refresh"}},
				})
				t.Setenv("ACCESS_REFRESH_GUARD_CONFIG", t.TempDir())
				entry := config.HostEntry{
					AuthType:          "bearer",
					LoginType:         config.AuthLoginOAuthDevice,
					OAuthToken:        "old-access",
					OAuthRefreshToken: "refresh-secret",
					CloudflareAccess:  true,
				}
				hosts, err := config.LoadHosts()
				if err != nil {
					t.Fatal(err)
				}
				hosts.Set("api.example", entry)
				if err := hosts.Save(); err != nil {
					t.Fatal(err)
				}
				var calls atomic.Int32
				opts := ClientOptions{
					Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
						calls.Add(1)
						return &http.Response{
							StatusCode: http.StatusTemporaryRedirect,
							Header:     http.Header{"Location": {target}},
							Body:       io.NopCloser(strings.NewReader(`{}`)),
							Request:    r,
						}, nil
					}),
				}
				_, err = refreshHostAuth(WithAccessSession(t.Context()), "api.example", entry, opts)
				if err == nil {
					t.Fatalf("refresh with Cloudflare Access followed 307 redirect to %s", target)
				}
				if calls.Load() != 1 {
					t.Fatalf("requests sent = %d, want 1", calls.Load())
				}
				if len(accessCalls(t, log)) != 1 {
					t.Fatalf("cloudflared calls = %d, want 1", len(accessCalls(t, log)))
				}
			})
		}
	})
}

func TestDisallowRedirectsOption(t *testing.T) {
	for _, status := range []int{307, 308} {
		for _, target := range []string{"https://other.example/steal", "/same-origin"} {
			t.Run(fmt.Sprintf("%d/%s", status, target), func(t *testing.T) {
				var calls atomic.Int32
				var callbackCalled atomic.Bool
				opts := ClientOptions{
					MaxRetries:        -1,
					DisallowRedirects: true,
					checkRedirect: func(*http.Request, []*http.Request) error {
						callbackCalled.Store(true)
						return nil
					},
					Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
						calls.Add(1)
						return redirectResponse(r, status, target, `{}`), nil
					}),
				}
				_, err := DoRaw(t.Context(), "https://api.example", "POST", "/oauth", map[string]string{"secret": "value"}, opts)
				if err == nil || ClassifyError(err).Code != CodeAPIError {
					t.Fatalf("DoRaw error = %v, want api_error", err)
				}
				if calls.Load() != 1 || callbackCalled.Load() {
					t.Fatalf("DoRaw calls=%d callbackCalled=%t", calls.Load(), callbackCalled.Load())
				}

				calls.Store(0)
				callbackCalled.Store(false)
				req, err := http.NewRequestWithContext(t.Context(), "POST", "https://api.example/oauth", strings.NewReader(`{"secret":"value"}`))
				if err != nil {
					t.Fatal(err)
				}
				resp, err := HTTPClient(opts).Do(req)
				if resp != nil && resp.Body != nil {
					resp.Body.Close()
				}
				if err == nil {
					t.Fatal("HTTPClient followed redirect when DisallowRedirects was true")
				}
				if calls.Load() != 1 || callbackCalled.Load() {
					t.Fatalf("HTTPClient calls=%d callbackCalled=%t", calls.Load(), callbackCalled.Load())
				}
			})
		}
	}
}
