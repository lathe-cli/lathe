package auth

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
	"github.com/lathe-cli/lathe/pkg/runtime"
)

func TestOAuthDeviceLoginRejectsRedirects(t *testing.T) {
	var crossOriginHits atomic.Int32
	var crossOriginLeaked atomic.Bool
	crossOrigin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		crossOriginHits.Add(1)
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "device-secret-code") || strings.Contains(string(body), "client-secret-value") {
			crossOriginLeaked.Store(true)
		}
		_, _ = io.WriteString(w, `{"device_code":"evil","verification_uri":"https://evil.example/verify","access_token":"stolen-access"}`)
	}))
	defer crossOrigin.Close()

	var downgradeHits atomic.Int32
	var downgradeLeaked atomic.Bool
	downgrade := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		downgradeHits.Add(1)
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "device-secret-code") || strings.Contains(string(body), "client-secret-value") {
			downgradeLeaked.Store(true)
		}
		_, _ = io.WriteString(w, `{"device_code":"downgraded","verification_uri":"http://evil.example/verify","access_token":"downgraded-access"}`)
	}))
	defer downgrade.Close()

	var sameOriginRedirectHits atomic.Int32
	var redirectEndpoint atomic.Value
	var currentStatus atomic.Int32
	var currentTarget atomic.Value
	var tokenBodyPayload atomic.Value
	tokenBodyPayload.Store(`{"access_token":"forged-from-3xx"}`)

	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirected" {
			sameOriginRedirectHits.Add(1)
			_, _ = io.WriteString(w, `{"device_code":"redirected","verification_uri":"https://example.com/verify","access_token":"redirected-access"}`)
			return
		}
		endpoint := redirectEndpoint.Load().(string)
		switch r.URL.Path {
		case "/start":
			if endpoint == "/start" {
				w.Header().Set("Location", currentTarget.Load().(string))
				w.WriteHeader(int(currentStatus.Load()))
				_ = json.NewEncoder(w).Encode(map[string]string{
					"device_code":      "forged-start",
					"verification_uri": "https://evil.example/forged",
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"device_code":      "device-secret-code",
				"verification_uri": "https://example.com/device",
				"expires_in":       10,
				"interval":         1,
			})
		case "/token":
			if endpoint == "/token" {
				w.Header().Set("Location", currentTarget.Load().(string))
				w.WriteHeader(int(currentStatus.Load()))
				_, _ = io.WriteString(w, tokenBodyPayload.Load().(string))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "ok"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer origin.Close()

	targets := []struct {
		name string
		url  string
	}{
		{name: "cross-origin", url: crossOrigin.URL + "/steal"},
		{name: "https-to-http-downgrade", url: downgrade.URL + "/downgrade"},
		{name: "same-origin", url: "/redirected"},
	}

	for _, endpoint := range []string{"/start", "/token"} {
		for _, status := range []int{301, 302, 303, 307, 308} {
			for _, target := range targets {
				t.Run(fmt.Sprintf("%s/%d/%s", strings.TrimPrefix(endpoint, "/"), status, target.name), func(t *testing.T) {
					crossOriginHits.Store(0)
					crossOriginLeaked.Store(false)
					downgradeHits.Store(0)
					downgradeLeaked.Store(false)
					sameOriginRedirectHits.Store(0)
					redirectEndpoint.Store(endpoint)
					currentStatus.Store(int32(status))
					currentTarget.Store(target.url)
					tokenBodyPayload.Store(`{"access_token":"forged-from-3xx"}`)

					m := &config.Manifest{
						CLI: config.CLIInfo{Name: "demo", ConfigDir: "demo", ConfigDirEnv: "DEMO_CONFIG_DIR", HostEnv: "DEMO_HOST"},
						Auth: config.AuthInfo{Login: &config.AuthLogin{
							Type:         config.AuthLoginOAuthDevice,
							StartPath:    "/start",
							TokenPath:    "/token",
							StartRequest: map[string]string{"client_secret": "client-secret-value"},
						}},
					}
					config.Bind(m)
					t.Setenv("DEMO_CONFIG_DIR", t.TempDir())

					root := newAuthRoot(m, origin.URL)
					root.SetArgs([]string{"auth", "login", "--auth-type", "oauth", "--no-browser", "--skip-validate", "--insecure"})

					err := root.Execute()
					if err == nil {
						t.Fatalf("oauth device %s followed %d redirect to %s", endpoint, status, target.name)
					}
					if runtime.ClassifyError(err).Code != runtime.CodeAPIError {
						t.Fatalf("error code = %q, want %q: %v", runtime.ClassifyError(err).Code, runtime.CodeAPIError, err)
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
				})
			}
		}
	}

	t.Run("token-307-pending-body-does-not-loop", func(t *testing.T) {
		crossOriginHits.Store(0)
		redirectEndpoint.Store("/token")
		currentStatus.Store(http.StatusTemporaryRedirect)
		currentTarget.Store(crossOrigin.URL + "/steal")
		tokenBodyPayload.Store(`{"error":"authorization_pending"}`)

		m := &config.Manifest{
			CLI: config.CLIInfo{Name: "demo", ConfigDir: "demo", ConfigDirEnv: "DEMO_CONFIG_DIR", HostEnv: "DEMO_HOST"},
			Auth: config.AuthInfo{Login: &config.AuthLogin{
				Type:      config.AuthLoginOAuthDevice,
				StartPath: "/start",
				TokenPath: "/token",
			}},
		}
		config.Bind(m)
		t.Setenv("DEMO_CONFIG_DIR", t.TempDir())

		root := newAuthRoot(m, origin.URL)
		root.SetArgs([]string{"auth", "login", "--auth-type", "oauth", "--no-browser", "--skip-validate", "--insecure"})

		err := root.Execute()
		if err == nil {
			t.Fatal("oauth device poll succeeded on 307")
		}
		if crossOriginHits.Load() != 0 {
			t.Fatalf("cross-origin target hit=%d", crossOriginHits.Load())
		}
	})

	t.Run("preserves-cloudflare-access-hint", func(t *testing.T) {
		for _, endpoint := range []string{"/start", "/token"} {
			t.Run(strings.TrimPrefix(endpoint, "/"), func(t *testing.T) {
				redirectEndpoint.Store(endpoint)
				currentStatus.Store(http.StatusFound)
				currentTarget.Store("https://team.cloudflareaccess.com/cdn-cgi/access/login")

				m := &config.Manifest{
					CLI: config.CLIInfo{Name: "demo", ConfigDir: "demo", ConfigDirEnv: "DEMO_CONFIG_DIR", HostEnv: "DEMO_HOST"},
					Auth: config.AuthInfo{Login: &config.AuthLogin{
						Type:      config.AuthLoginOAuthDevice,
						StartPath: "/start",
						TokenPath: "/token",
					}},
				}
				config.Bind(m)
				t.Setenv("DEMO_CONFIG_DIR", t.TempDir())

				root := newAuthRoot(m, origin.URL)
				root.SetArgs([]string{"auth", "login", "--auth-type", "oauth", "--no-browser", "--skip-validate", "--insecure"})

				err := root.Execute()
				var le *runtime.LatheError
				if !errors.As(err, &le) || !strings.Contains(le.Message, "Cloudflare Access login is required") {
					t.Fatalf("expected Cloudflare Access login hint for %s, got: %v", endpoint, err)
				}
			})
		}
	})

	t.Run("direct-poll-rejects-307-without-caller-opt-in", func(t *testing.T) {
		crossOriginHits.Store(0)
		crossOriginLeaked.Store(false)
		redirectEndpoint.Store("/token")
		currentStatus.Store(http.StatusTemporaryRedirect)
		currentTarget.Store(crossOrigin.URL + "/steal")
		tokenBodyPayload.Store(`{"access_token":"forged"}`)

		m := &config.Manifest{
			CLI: config.CLIInfo{Name: "demo", ConfigDir: "demo", ConfigDirEnv: "DEMO_CONFIG_DIR", HostEnv: "DEMO_HOST"},
			Auth: config.AuthInfo{Login: &config.AuthLogin{
				Type:      config.AuthLoginOAuthDevice,
				StartPath: "/start",
				TokenPath: "/token",
			}},
		}
		root := newAuthRoot(m, origin.URL)
		root.SetContext(t.Context())
		_, err := pollOAuthDeviceToken(root, origin.URL, m.Auth.Login, oauthDeviceStartResponse{
			DeviceCode: "device-secret-code",
			ExpiresIn:  10,
			Interval:   1,
		}, "", "demo on host", runtime.ClientOptions{Insecure: true})
		if err == nil {
			t.Fatal("direct pollOAuthDeviceToken followed 307 redirect")
		}
		if crossOriginHits.Load() != 0 || crossOriginLeaked.Load() {
			t.Fatalf("cross-origin target hit=%d leaked=%t", crossOriginHits.Load(), crossOriginLeaked.Load())
		}
	})
}
