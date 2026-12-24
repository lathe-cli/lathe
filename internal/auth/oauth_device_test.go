package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/lathe-cli/lathe/internal/testutil"
	"github.com/lathe-cli/lathe/pkg/config"
)

func TestDecodeOAuthDeviceTokenLargeExpiresIn(t *testing.T) {
	for _, want := range []int64{2592000, 31536000} {
		data, err := json.Marshal(map[string]any{
			"access_token": "tok-large",
			"expires_in":   want,
		})
		testutil.Require(t, err == nil, "marshal: %v", err)
		token, err := decodeOAuthDeviceToken(data, config.AuthLoginPollResponse{})
		testutil.Require(t, err == nil, "decode expires_in=%d: %v", want, err)
		testutil.Check(t, token.AccessToken == "tok-large", "access_token = %q", token.AccessToken)
		testutil.Check(t, token.ExpiresIn == want, "expires_in = %d, want %d", token.ExpiresIn, want)
	}
}

func TestDecodeOAuthDeviceTokenRejectsInvalidExpiresInAndTrailingData(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		wantErr string
	}{
		{name: "fractional float", payload: `{"access_token":"tok","expires_in":3600.5}`, wantErr: "must be an integer"},
		{name: "non-numeric string", payload: `{"access_token":"tok","expires_in":"soon"}`, wantErr: "must be an integer"},
		{name: "boolean", payload: `{"access_token":"tok","expires_in":true}`, wantErr: "must be an integer"},
		{name: "trailing data", payload: `{"access_token":"tok","expires_in":3600}{"extra":1}`, wantErr: "trailing"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := decodeOAuthDeviceToken([]byte(tc.payload), config.AuthLoginPollResponse{})
			testutil.Require(t, err != nil, "expected error for %s", tc.name)
			testutil.Check(t, strings.Contains(err.Error(), tc.wantErr), "err = %q, want %q", err.Error(), tc.wantErr)
		})
	}
}

func TestOAuthDeviceLoginHandlesLargeAndNegativeExpiresIn(t *testing.T) {
	cases := []struct {
		name       string
		expiresIn  int64
		wantExpiry bool
	}{
		{name: "30-day expiry", expiresIn: 2592000, wantExpiry: true},
		{name: "negative expiry ignored", expiresIn: -10, wantExpiry: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/start":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"device_code":      "device-1",
						"verification_uri": "https://example.com/device",
						"expires_in":       60,
					})
				case "/token":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"access_token": "access-large",
						"expires_in":   tc.expiresIn,
					})
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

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

			before := time.Now().Unix()
			root := newAuthRoot(m, srv.URL)
			root.SetArgs([]string{"auth", "login", "--auth-type", "oauth", "--no-browser", "--skip-validate"})
			testutil.NoError(t, root.Execute())

			hosts, err := config.LoadHosts()
			testutil.Require(t, err == nil, "LoadHosts: %v", err)
			entry, ok := hosts.Get(srv.URL)
			testutil.Require(t, ok, "host not saved")
			if tc.wantExpiry {
				testutil.Require(t, entry.OAuthExpiresAt >= before+tc.expiresIn-5, "OAuthExpiresAt = %d, before = %d", entry.OAuthExpiresAt, before)
			} else {
				testutil.Require(t, entry.OAuthExpiresAt == 0, "OAuthExpiresAt = %d, want 0", entry.OAuthExpiresAt)
			}
		})
	}
}
