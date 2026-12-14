package config

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"
)

func keyringHosts(t *testing.T) *Hosts {
	t.Helper()
	keyring.MockInit()
	previous := credentialKeyring
	credentialKeyring = systemKeyring{}
	t.Cleanup(func() { credentialKeyring = previous })
	t.Setenv("LATHE_CREDENTIAL_STORAGE", "keyring")
	for _, name := range []string{"CI", "SSH_CONNECTION", "SSH_TTY", "SSH_CLIENT"} {
		t.Setenv(name, "")
	}
	t.Setenv("DISPLAY", ":keyring-test")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "keyring-test")
	h, err := loadHostsPath(filepath.Join(t.TempDir(), "hosts.yml"))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func reloadKeyringHosts(t *testing.T, h *Hosts) *Hosts {
	t.Helper()
	next, err := loadHostsPath(h.path)
	if err != nil {
		t.Fatal(err)
	}
	return next
}

func requirePrivateHostFile(t *testing.T, h *Hosts, secrets ...string) {
	t.Helper()
	data, err := os.ReadFile(h.path)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range secrets {
		if strings.Contains(string(data), secret) {
			t.Fatal("hosts.yml contains a plaintext secret")
		}
	}
	info, err := os.Stat(h.path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("hosts.yml is not private")
	}
}

func TestKeyringCredentialsRoundTrip(t *testing.T) {
	h := keyringHosts(t)
	entry := HostEntry{AuthType: "bearer", LoginType: AuthLoginOAuthPKCE, User: "user", BasicUser: "basic-user", OAuthToken: "private-access", OAuthRefreshToken: "private-refresh", APIKey: "private-api", BasicPassword: "private-password", OAuthNonce: "private-nonce", OAuthIssuer: "https://issuer.example", OAuthClientID: "client", OAuthSubject: "subject", OAuthExpiresAt: 12345, Contexts: map[string]string{"workspace": "one"}, Selected: true, Insecure: true, CloudflareAccess: true}
	h.SetCredentials("HTTPS://API.EXAMPLE:443/", entry)
	if err := h.Save(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		requirePrivateHostFile(t, h, "private-access", "private-refresh", "private-api", "private-password", "private-nonce")
		h = reloadKeyringHosts(t, h)
		got, ok := h.Get("api.example")
		if !ok || secretsOf(got) != secretsOf(entry) || got.OAuthIssuer != entry.OAuthIssuer || got.OAuthExpiresAt != entry.OAuthExpiresAt || got.Contexts["workspace"] != "one" || !got.Selected || !got.Insecure || !got.CloudflareAccess || got.BasicUser != "basic-user" {
			t.Fatal("credentials or metadata did not round trip")
		}
		if h.CredentialStorage("api.example") != "keyring" {
			t.Fatal("missing keyring marker")
		}
		if err := h.Save(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestKeyringRefreshAndMetadata(t *testing.T) {
	h := keyringHosts(t)
	h.SetCredentials("api.example", HostEntry{OAuthToken: "first-access", OAuthRefreshToken: "first-refresh", OAuthExpiresAt: 100})
	if err := h.Save(); err != nil {
		t.Fatal(err)
	}
	firstSlot := h.stored["api.example"].CredentialSlot
	entry, ok := h.Get("api.example")
	if !ok {
		t.Fatal("missing credential")
	}
	entry.Contexts = map[string]string{"workspace": "one"}
	h.Set("api.example", entry)
	if err := h.Save(); err != nil {
		t.Fatal(err)
	}
	if h.stored["api.example"].CredentialSlot != firstSlot {
		t.Fatal("metadata update rotated credentials")
	}
	entry.OAuthToken, entry.OAuthRefreshToken, entry.OAuthExpiresAt = "second-access", "second-refresh", 200
	h.Set("api.example", entry)
	if err := h.Save(); err != nil {
		t.Fatal(err)
	}
	reloaded := reloadKeyringHosts(t, h)
	got, ok := reloaded.Get("api.example")
	if !ok || got.OAuthToken != "second-access" || got.OAuthRefreshToken != "second-refresh" || got.OAuthExpiresAt != 200 || got.Contexts["workspace"] != "one" || reloaded.stored["api.example"].CredentialSlot == firstSlot {
		t.Fatal("rotated credentials and expiry did not commit together")
	}
	service, account, err := h.credentialAddress("api.example", firstSlot)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := credentialKeyring.Get(service, account); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatal("previous credentials remain after rotation")
	}
	requirePrivateHostFile(t, h, "first-access", "second-access", "first-refresh", "second-refresh")
}

func TestKeyringLogoutDeletesBothSlots(t *testing.T) {
	h := keyringHosts(t)
	h.SetCredentials("api.example", HostEntry{OAuthToken: "access"})
	if err := h.Save(); err != nil {
		t.Fatal(err)
	}
	service, inactive, err := h.credentialAddress("api.example", "b")
	if err != nil {
		t.Fatal(err)
	}
	if err := credentialKeyring.Set(service, inactive, "interrupted-write"); err != nil {
		t.Fatal(err)
	}
	h = reloadKeyringHosts(t, h)
	if !h.Delete("api.example") {
		t.Fatal("host was not removed")
	}
	if err := h.Save(); err != nil {
		t.Fatal(err)
	}
	for _, slot := range []string{"a", "b"} {
		service, account, err := h.credentialAddress("api.example", slot)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := credentialKeyring.Get(service, account); !errors.Is(err, keyring.ErrNotFound) {
			t.Fatal("logout left a secret in the keyring")
		}
	}
	if len(reloadKeyringHosts(t, h).Names()) != 0 {
		t.Fatal("logout left a host entry")
	}
}

func TestKeyringLegacyAndExplicitFile(t *testing.T) {
	h := keyringHosts(t)
	if err := os.WriteFile(h.path, []byte("api.example: {oauth_token: legacy-access, oauth_refresh_token: legacy-refresh}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	h = reloadKeyringHosts(t, h)
	e, ok := h.Get("api.example")
	if !ok || e.OAuthToken != "legacy-access" || e.OAuthRefreshToken != "legacy-refresh" {
		t.Fatal("legacy credentials are unreadable")
	}
	e.OAuthToken = "rotated-legacy"
	h.Set("api.example", e)
	if err := h.Save(); err != nil || h.CredentialStorage("api.example") != "file" {
		t.Fatal("implicit refresh migrated legacy credentials")
	}
	h.SetCredentials("api.example", e)
	if err := h.Save(); err != nil {
		t.Fatal(err)
	}
	requirePrivateHostFile(t, h, "rotated-legacy", "legacy-refresh")
	t.Setenv("LATHE_CREDENTIAL_STORAGE", "file")
	h.SetCredentials("api.example", HostEntry{OAuthToken: "explicit-file"})
	if err := h.Save(); err != nil {
		t.Fatal(err)
	}
	if h.CredentialStorage("api.example") != "file" {
		t.Fatal("explicit file login did not move credentials")
	}
	service, account, _ := h.credentialAddress("api.example", "a")
	if _, err := credentialKeyring.Get(service, account); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatal("migration left old keyring credentials")
	}
}

func TestKeyringConfigIdentity(t *testing.T) {
	h := keyringHosts(t)
	other := keyringHosts(t)
	a, _, err := h.credentialAddress("api.example", "a")
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := other.credentialAddress("api.example", "a")
	if err != nil || a == b {
		t.Fatal("configuration directories share a credential identity")
	}
	root := t.TempDir()
	target, alias := filepath.Join(root, "target"), filepath.Join(root, "alias")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, alias); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(alias, "new", "hosts.yml")
	before, err := canonicalHostsPath(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	after, err := canonicalHostsPath(path)
	if err != nil || before != after {
		t.Fatal("credential identity changed after directory creation")
	}
}

func TestKeyringMutateHosts(t *testing.T) {
	_ = keyringHosts(t)
	m, err := Load([]byte("cli: {name: keyringtest}"))
	if err != nil {
		t.Fatal(err)
	}
	Bind(m)
	t.Setenv(m.CLI.ConfigDirEnv, t.TempDir())
	if err := MutateHosts(context.Background(), func(h *Hosts) error {
		h.SetCredentials("api.example", HostEntry{OAuthToken: "private-mutation"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	h, err := LoadHosts()
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := h.Get("api.example")
	if !ok || entry.OAuthToken != "private-mutation" {
		t.Fatal("host transaction did not save the keyring credential")
	}
	requirePrivateHostFile(t, h, "private-mutation")
}

func TestKeyringConcurrentRotationAndRead(t *testing.T) {
	h := keyringHosts(t)
	h.SetCredentials("api.example", HostEntry{OAuthToken: "access", OAuthRefreshToken: "refresh"})
	if err := h.Save(); err != nil {
		t.Fatal(err)
	}
	m, err := Load([]byte("cli: {name: keyringtest}"))
	if err != nil {
		t.Fatal(err)
	}
	Bind(m)
	t.Setenv(m.CLI.ConfigDirEnv, filepath.Dir(h.path))
	errors := make(chan error, 1)
	go func() {
		for range 20 {
			if err := MutateHosts(context.Background(), func(hosts *Hosts) error {
				e, ok := hosts.Get("api.example")
				if !ok {
					return os.ErrNotExist
				}
				e.OAuthToken += "x"
				hosts.Set("api.example", e)
				return nil
			}); err != nil {
				errors <- err
				return
			}
		}
		errors <- nil
	}()
	failed := false
	for range 20 {
		if e, ok := h.Get("api.example"); !ok || !strings.HasPrefix(e.OAuthToken, "access") || e.OAuthRefreshToken != "refresh" {
			failed = true
		}
	}
	if err := <-errors; err != nil || failed {
		t.Fatal("concurrent credential rotation exposed an unavailable or inconsistent credential")
	}
}
