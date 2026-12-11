package lathe

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/lathe-cli/lathe/pkg/config"
	"github.com/lathe-cli/lathe/pkg/runtime"
	"github.com/spf13/cobra"
)

type pkceIssuer struct {
	t          *testing.T
	server     *httptest.Server
	key        *rsa.PrivateKey
	mu         sync.Mutex
	auth       url.Values
	invalid    string
	refreshes  int
	tokenCalls int
}

func newPKCEIssuer(t *testing.T, invalid string) *pkceIssuer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	s := &pkceIssuer{t: t, key: key, invalid: invalid}
	s.server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.server.Close)
	return s
}

func (s *pkceIssuer) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Header.Get("Authorization") != "" || r.Header.Get("Cf-Access-Token") != "" {
		s.t.Error("API credentials reached issuer")
	}
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		issuer, tokenURL := s.server.URL, s.server.URL+"/token"
		if s.invalid == "discovery-issuer" {
			issuer += "/wrong"
		}
		if s.invalid == "insecure-endpoint" {
			tokenURL = "http://192.0.2.1/token"
		}
		if s.invalid == "redirect" {
			http.Redirect(w, r, s.server.URL+"/leak", http.StatusFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"issuer": issuer, "authorization_endpoint": s.server.URL + "/authorize", "token_endpoint": tokenURL, "jwks_uri": s.server.URL + "/jwks", "id_token_signing_alg_values_supported": []string{"RS256"}})
	case "/authorize":
		s.auth = r.URL.Query()
		if s.auth.Get("code_challenge_method") != "S256" || len(s.auth.Get("code_challenge")) != 43 || s.auth.Get("response_type") != "code" {
			s.t.Error("missing S256 authorization parameters")
		}
		callback, err := url.Parse(s.auth.Get("redirect_uri"))
		if err != nil {
			s.t.Error(err)
			return
		}
		query := url.Values{"code": {"test-code"}, "state": {s.auth.Get("state")}}
		callback.RawQuery = query.Encode()
		for _, bad := range []string{"wrong-state", "wrong-host", "duplicate-state"} {
			forged := *callback
			q := forged.Query()
			if bad == "wrong-state" {
				q.Set("state", "forged")
			}
			if bad == "duplicate-state" {
				q.Add("state", s.auth.Get("state"))
			}
			forged.RawQuery = q.Encode()
			req, _ := http.NewRequest(http.MethodGet, forged.String(), nil)
			if bad == "wrong-host" {
				req.Host = "attacker.invalid"
			}
			response, err := http.DefaultClient.Do(req)
			if err != nil {
				s.t.Error(err)
				continue
			}
			response.Body.Close()
			if response.StatusCode != http.StatusBadRequest {
				s.t.Errorf("forged callback accepted: %s", bad)
			}
		}
		if s.invalid == "denied" {
			query.Del("code")
			query.Set("error", "access_denied")
			callback.RawQuery = query.Encode()
		}
		http.Redirect(w, r, callback.String(), http.StatusFound)
	case "/token":
		s.tokenCalls++
		if err := r.ParseForm(); err != nil {
			s.t.Error(err)
			return
		}
		if r.Method != http.MethodPost || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") || r.Form.Get("client_id") != "public-client" {
			s.t.Error("invalid public client token request")
		}
		token := "access-initial"
		if r.Form.Get("grant_type") == "refresh_token" {
			s.refreshes++
			if r.Form.Get("refresh_token") != "refresh-initial" {
				s.t.Error("wrong refresh token")
			}
			token = "access-refreshed"
			if s.invalid == "refresh-error" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":"invalid_grant","error_description":"refresh-initial test-code"}`)
				return
			}
		} else {
			challenge := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			if r.Form.Get("grant_type") != "authorization_code" || r.Form.Get("code") != "test-code" || base64.RawURLEncoding.EncodeToString(challenge[:]) != s.auth.Get("code_challenge") || r.Form.Get("redirect_uri") != s.auth.Get("redirect_uri") {
				s.t.Error("PKCE exchange did not bind code and callback")
			}
		}
		digest := sha256.Sum256([]byte(token))
		claims := map[string]any{"iss": s.server.URL, "sub": "user-1", "aud": "public-client", "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(), "nonce": s.auth.Get("nonce"), "at_hash": base64.RawURLEncoding.EncodeToString(digest[:16])}
		switch s.invalid {
		case "nonce":
			claims["nonce"] = "wrong"
		case "audience":
			claims["aud"] = "api-audience"
		case "issuer":
			claims["iss"] = s.server.URL + "/wrong"
		case "expired":
			claims["exp"] = time.Now().Add(-time.Hour).Unix()
		case "hash":
			claims["at_hash"] = "wrong"
		case "azp":
			claims["azp"] = "other-client"
		case "multi-audience":
			claims["aud"] = []string{"public-client", "other-client"}
		case "refresh-subject":
			if s.refreshes > 0 {
				claims["sub"] = "another-user"
			}
		}
		signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: s.key}, (&jose.SignerOptions{}).WithHeader("kid", "test-key"))
		if err != nil {
			s.t.Error(err)
			return
		}
		payload, _ := json.Marshal(claims)
		signed, err := signer.Sign(payload)
		if err != nil {
			s.t.Error(err)
			return
		}
		raw, err := signed.CompactSerialize()
		if err != nil {
			s.t.Error(err)
			return
		}
		if s.invalid == "signature" {
			parts := strings.Split(raw, ".")
			parts[2] = base64.RawURLEncoding.EncodeToString(make([]byte, 256))
			raw = strings.Join(parts, ".")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": token, "refresh_token": strings.Replace(token, "access", "refresh", 1), "token_type": "Bearer", "expires_in": 30, "id_token": raw})
	case "/jwks":
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &s.key.PublicKey, KeyID: "test-key", Algorithm: "RS256", Use: "sig"}}})
	default:
		s.t.Errorf("unexpected issuer request: %s", r.URL.Path)
		http.NotFound(w, r)
	}
}

type pkceBrowser struct {
	bytes.Buffer
	t    *testing.T
	done chan struct{}
	once sync.Once
}

func (b *pkceBrowser) Write(data []byte) (int, error) {
	n, err := b.Buffer.Write(data)
	if strings.HasPrefix(string(data), "Open this URL to sign in: ") {
		b.once.Do(func() {
			raw := strings.TrimSpace(strings.TrimPrefix(string(data), "Open this URL to sign in: "))
			go func() {
				defer close(b.done)
				response, err := http.Get(raw)
				if err != nil {
					b.t.Error(err)
					return
				}
				response.Body.Close()
			}()
		})
	}
	return n, err
}

func pkceManifest(t *testing.T, issuer string) *config.Manifest {
	t.Helper()
	m, err := config.Load([]byte(fmt.Sprintf("cli:\n  name: pkce\n  config_dir_env: PKCE_TEST_CONFIG\nauth:\n  default_type: oauth\n  login:\n    type: oauth_pkce\n    issuer: %q\n    client_id: public-client\n    audience: api-audience\n", issuer)))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func pkceRoot(t *testing.T, m *config.Manifest) *cobra.Command {
	t.Helper()
	root := NewApp(m)
	if err := runtime.BuildFlat(root, "api", []runtime.CommandSpec{{Group: "User", Use: "me", Method: "GET", PathTpl: "/me", Security: &runtime.SecurityHint{}}}); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestOAuthPKCELoginAndRefresh(t *testing.T) {
	for _, alias := range []string{"auth", "hidden"} {
		t.Run(alias, func(t *testing.T) {
			s := newPKCEIssuer(t, "")
			apiCalls := 0
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				apiCalls++
				if r.Header.Get("Authorization") != "Bearer access-refreshed" {
					t.Error("API did not use refreshed bearer")
				}
				_, _ = io.WriteString(w, `{"id":"user-1"}`)
			}))
			defer api.Close()
			t.Setenv("PKCE_TEST_CONFIG", t.TempDir())
			m := pkceManifest(t, s.server.URL)
			m.Auth.Login.ClientIDEnv = "PKCE_TEST_CLIENT"
			m.Auth.Login.ClientID = "unused-default"
			t.Setenv("PKCE_TEST_CLIENT", "public-client")
			root := pkceRoot(t, m)
			browser := &pkceBrowser{t: t, done: make(chan struct{})}
			root.SetErr(browser)
			root.SetOut(io.Discard)
			args := []string{"login", "--hostname", api.URL, "--no-browser", "--step-up"}
			if alias == "auth" {
				args = append([]string{"auth"}, args...)
			} else {
				t.Setenv("PKCE_TEST_CLIENT", "unused-env")
				args = append(args, "--client-id", "public-client", "--issuer", s.server.URL, "--audience", "api-audience", "--callback", "http://127.0.0.1:0/custom")
			}
			root.SetArgs(args)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if err := root.ExecuteContext(ctx); err != nil {
				t.Fatal(err)
			}
			<-browser.done
			hosts, err := config.LoadHosts()
			if err != nil {
				t.Fatal(err)
			}
			entry, ok := hosts.Get(api.URL)
			if !ok || entry.LoginType != config.AuthLoginOAuthPKCE || entry.OAuthIssuer != s.server.URL || entry.OAuthClientID != "public-client" || entry.OAuthSubject != "user-1" || entry.OAuthNonce == "" {
				t.Fatal("login metadata not persisted")
			}
			s.mu.Lock()
			prompt, audience := s.auth.Get("prompt"), s.auth.Get("audience")
			s.mu.Unlock()
			if prompt != "login" || audience != "api-audience" {
				t.Fatal("login overrides were not sent")
			}
			m.Auth.Login.Issuer = "https://unused.invalid"
			m.Auth.Login.ClientID = "new-client"
			root = pkceRoot(t, m)
			root.SetOut(io.Discard)
			root.SetErr(io.Discard)
			root.SetArgs([]string{"user", "me", "-o", "json"})
			if err := root.ExecuteContext(ctx); err != nil {
				t.Fatal(err)
			}
			hosts, err = config.LoadHosts()
			if err != nil {
				t.Fatal(err)
			}
			entry, _ = hosts.Get(api.URL)
			s.mu.Lock()
			refreshes := s.refreshes
			s.mu.Unlock()
			if apiCalls != 1 || refreshes != 1 || entry.OAuthToken != "access-refreshed" || entry.OAuthRefreshToken != "refresh-refreshed" {
				t.Fatal("refresh did not rotate and persist credentials")
			}
			info, err := os.Stat(filepath.Join(os.Getenv("PKCE_TEST_CONFIG"), "hosts.yml"))
			if err != nil || info.Mode().Perm() != 0600 {
				t.Fatal("credential file permissions are not private")
			}
		})
	}
}

func TestOAuthPKCERejectsInvalidIdentity(t *testing.T) {
	for _, invalid := range []string{"nonce", "audience", "issuer", "expired", "hash", "signature", "azp", "multi-audience", "discovery-issuer", "insecure-endpoint", "redirect", "denied"} {
		t.Run(invalid, func(t *testing.T) {
			s := newPKCEIssuer(t, invalid)
			t.Setenv("PKCE_TEST_CONFIG", t.TempDir())
			m := pkceManifest(t, s.server.URL)
			root := pkceRoot(t, m)
			config.Bind(m)
			hosts, err := config.LoadHosts()
			if err != nil {
				t.Fatal(err)
			}
			hosts.Set("api.example", config.HostEntry{AuthType: "bearer", OAuthToken: "existing-token", Selected: true})
			if err := hosts.Save(); err != nil {
				t.Fatal(err)
			}
			browser := &pkceBrowser{t: t, done: make(chan struct{})}
			root.SetErr(browser)
			root.SetOut(io.Discard)
			root.SetArgs([]string{"auth", "login", "--no-browser"})
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if err := root.ExecuteContext(ctx); err == nil {
				t.Fatal("invalid identity accepted")
			} else if ctx.Err() != nil {
				t.Fatalf("negative check did not reach identity validation: %v", err)
			}
			if invalid != "discovery-issuer" && invalid != "insecure-endpoint" && invalid != "redirect" {
				<-browser.done
			}
			hosts, err = config.LoadHosts()
			if err != nil {
				t.Fatal(err)
			}
			entry, _ := hosts.Get("api.example")
			if entry.OAuthToken != "existing-token" {
				t.Fatal("failed login changed existing credentials")
			}
			s.mu.Lock()
			calls := s.tokenCalls
			s.mu.Unlock()
			if calls > 1 {
				t.Fatal("authorization code was replayed")
			}
		})
	}
}

func TestOAuthPKCERefreshFailurePreservesCredentials(t *testing.T) {
	for _, invalid := range []string{"refresh-error", "refresh-subject", "signature"} {
		t.Run(invalid, func(t *testing.T) {
			s := newPKCEIssuer(t, "")
			apiCalls := 0
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { apiCalls++; w.WriteHeader(http.StatusNoContent) }))
			defer api.Close()
			t.Setenv("PKCE_TEST_CONFIG", t.TempDir())
			m := pkceManifest(t, s.server.URL)
			root := pkceRoot(t, m)
			browser := &pkceBrowser{t: t, done: make(chan struct{})}
			root.SetErr(browser)
			root.SetOut(io.Discard)
			root.SetArgs([]string{"auth", "login", "--hostname", api.URL, "--no-browser"})
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if err := root.ExecuteContext(ctx); err != nil {
				t.Fatal(err)
			}
			<-browser.done
			s.mu.Lock()
			s.invalid = invalid
			s.mu.Unlock()
			root = pkceRoot(t, m)
			var output bytes.Buffer
			root.SetErr(&output)
			root.SetOut(&output)
			root.SetArgs([]string{"user", "me"})
			err := root.ExecuteContext(ctx)
			if err == nil || apiCalls != 0 {
				t.Fatal("API executed after failed refresh")
			}
			if strings.Contains(err.Error()+output.String(), "refresh-initial") || strings.Contains(err.Error()+output.String(), "test-code") {
				t.Fatal("OAuth error exposed credentials")
			}
			hosts, err := config.LoadHosts()
			if err != nil {
				t.Fatal(err)
			}
			entry, _ := hosts.Get(api.URL)
			if entry.OAuthToken != "access-initial" || entry.OAuthRefreshToken != "refresh-initial" {
				t.Fatal("failed refresh changed credentials")
			}
			s.mu.Lock()
			calls := s.tokenCalls
			s.mu.Unlock()
			if calls != 2 {
				t.Fatal("refresh was replayed")
			}
		})
	}
}

func TestOAuthPKCERejectsUnsafeURLs(t *testing.T) {
	for _, configuration := range []string{
		`issuer: http://192.0.2.1`,
		`issuer: https://user:password@example.com`,
		`redirect_uri: http://0.0.0.0:8000/callback`,
		`redirect_uri: http://localhost:8000/callback`,
		`redirect_uri: http://127.0.0.1:8000/callback?target=external`,
		`redirect_uri: https://127.0.0.1:8000/callback`,
	} {
		if _, err := config.Load([]byte("cli:\n  name: pkce\nauth:\n  login:\n    type: oauth_pkce\n    " + configuration + "\n")); err == nil {
			t.Fatalf("unsafe OAuth URL accepted: %s", configuration)
		}
	}
}
