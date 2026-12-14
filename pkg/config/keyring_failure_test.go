package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"
)

type faultKeyring struct {
	credentialStore
	getError    error
	setError    error
	deleteError error
	afterSet    func()
	calls       int
}

func (s *faultKeyring) Get(service, account string) (string, error) {
	s.calls++
	if s.getError != nil {
		return "", s.getError
	}
	return s.credentialStore.Get(service, account)
}

func (s *faultKeyring) Set(service, account, value string) error {
	s.calls++
	if s.setError != nil {
		return s.setError
	}
	err := s.credentialStore.Set(service, account, value)
	if err == nil && s.afterSet != nil {
		s.afterSet()
	}
	return err
}

func (s *faultKeyring) Delete(service, account string) error {
	s.calls++
	if s.deleteError != nil {
		return s.deleteError
	}
	return s.credentialStore.Delete(service, account)
}

func autoKeyringHosts(t *testing.T) *Hosts {
	t.Helper()
	_ = keyringHosts(t)
	m, err := Load([]byte("cli: {name: keyringtest}"))
	if err != nil {
		t.Fatal(err)
	}
	Bind(m)
	t.Setenv("LATHE_CREDENTIAL_STORAGE", "auto")
	t.Setenv(m.CLI.ConfigDirEnv, "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, name := range []string{"CI", "SSH_CONNECTION", "SSH_TTY", "SSH_CLIENT"} {
		t.Setenv(name, "")
	}
	t.Setenv("DISPLAY", ":test")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "test-only")
	path, err := hostsPath()
	if err != nil {
		t.Fatal(err)
	}
	h, err := loadHostsPath(path)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestKeyringUnavailableFallback(t *testing.T) {
	h := autoKeyringHosts(t)
	credentialKeyring = &faultKeyring{credentialStore: systemKeyring{}, setError: errors.New("private-provider-error")}
	h.SetCredentials("api.example", HostEntry{OAuthToken: "private-fallback"})
	if err := h.Save(); err != nil {
		t.Fatal(err)
	}
	h = reloadKeyringHosts(t, h)
	e, ok := h.Get("api.example")
	if !ok || e.OAuthToken != "private-fallback" || h.CredentialStorage("api.example") != "file" {
		t.Fatal("unavailable keyring did not use file credentials")
	}
	requirePrivateHostFile(t, h)
}

func TestKeyringHeadlessAndScratchIsolation(t *testing.T) {
	for _, mode := range []string{"custom-config", "scratch-path", "CI", "SSH_CONNECTION", "SSH_TTY", "SSH_CLIENT"} {
		t.Run(mode, func(t *testing.T) {
			h := autoKeyringHosts(t)
			store := &faultKeyring{credentialStore: systemKeyring{}, setError: errors.New("unexpected keyring access")}
			credentialKeyring = store
			switch mode {
			case "custom-config":
				t.Setenv(Active().CLI.ConfigDirEnv, t.TempDir())
			case "scratch-path":
				h.path = filepath.Join(t.TempDir(), "hosts.yml")
			default:
				t.Setenv(mode, "1")
			}
			h.SetCredentials("api.example", HostEntry{OAuthToken: "headless-access"})
			if err := h.Save(); err != nil || store.calls != 0 {
				t.Fatal("headless or scratch storage accessed the OS keyring")
			}
			requirePrivateHostFile(t, h)
		})
	}
}

func TestKeyringReadFailureIsolatesHost(t *testing.T) {
	h := keyringHosts(t)
	h.SetCredentials("broken.example", HostEntry{OAuthToken: "keyring-token"})
	if err := h.Save(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LATHE_CREDENTIAL_STORAGE", "file")
	h.SetCredentials("working.example", HostEntry{OAuthToken: "file-token"})
	if err := h.Save(); err != nil {
		t.Fatal(err)
	}
	store := &faultKeyring{credentialStore: systemKeyring{}, getError: errors.New("secret-provider-error")}
	credentialKeyring = store
	h = reloadKeyringHosts(t, h)
	if store.calls != 0 || len(h.Names()) != 2 {
		t.Fatal("loading metadata accessed the keyring")
	}
	if _, ok := h.Metadata("broken.example"); !ok || store.calls != 0 {
		t.Fatal("metadata is unavailable")
	}
	if _, ok := h.Get("broken.example"); ok {
		t.Fatal("unreadable credential was presented as valid")
	}
	if e, ok := h.Get("working.example"); !ok || e.OAuthToken != "file-token" {
		t.Fatal("one broken keyring host blocked another host")
	}
	h.Select("working.example")
	if err := h.Save(); err != nil {
		t.Fatal("host selection requires a working keyring")
	}
}

func TestKeyringWriteFailurePreservesCredentials(t *testing.T) {
	h := keyringHosts(t)
	h.SetCredentials("api.example", HostEntry{OAuthToken: "first-token", OAuthRefreshToken: "first-refresh"})
	if err := h.Save(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(h.path)
	if err != nil {
		t.Fatal(err)
	}
	credentialKeyring = &faultKeyring{credentialStore: systemKeyring{}, setError: errors.New("private-set-error")}
	h.SetCredentials("api.example", HostEntry{OAuthToken: "next-token", OAuthRefreshToken: "next-refresh"})
	if err := h.Save(); err == nil || strings.Contains(err.Error(), "private-set-error") {
		t.Fatal("keyring write failure was hidden or leaked provider data")
	}
	credentialKeyring = systemKeyring{}
	after, err := os.ReadFile(h.path)
	if err != nil || string(before) != string(after) {
		t.Fatal("failed write changed hosts.yml")
	}
	e, ok := reloadKeyringHosts(t, h).Get("api.example")
	if !ok || e.OAuthToken != "first-token" || e.OAuthRefreshToken != "first-refresh" {
		t.Fatal("failed write destroyed previous credentials")
	}
}

func TestKeyringFileConflictRollsBackNewSlot(t *testing.T) {
	h := keyringHosts(t)
	h.SetCredentials("api.example", HostEntry{OAuthToken: "first-token"})
	if err := h.Save(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(h.path)
	if err != nil {
		t.Fatal(err)
	}
	credentialKeyring = &faultKeyring{credentialStore: systemKeyring{}, afterSet: func() {
		if err := os.WriteFile(h.path, append(before, '\n'), 0600); err != nil {
			t.Fatal(err)
		}
	}}
	h.SetCredentials("api.example", HostEntry{OAuthToken: "next-token"})
	if err := h.Save(); err == nil {
		t.Fatal("concurrent file update was overwritten")
	}
	credentialKeyring = systemKeyring{}
	e, ok := reloadKeyringHosts(t, h).Get("api.example")
	if !ok || e.OAuthToken != "first-token" {
		t.Fatal("failed file save changed the active credential")
	}
	service, account, _ := h.credentialAddress("api.example", "b")
	if _, err := credentialKeyring.Get(service, account); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatal("failed save left a staged credential")
	}
}

func TestKeyringLogoutFailureAndMissingSecret(t *testing.T) {
	h := keyringHosts(t)
	h.SetCredentials("api.example", HostEntry{OAuthToken: "logout-token"})
	if err := h.Save(); err != nil {
		t.Fatal(err)
	}
	credentialKeyring = &faultKeyring{credentialStore: systemKeyring{}, deleteError: errors.New("locked")}
	h.Delete("api.example")
	if err := h.Save(); err == nil {
		t.Fatal("logout succeeded without removing the keyring credential")
	}
	h = reloadKeyringHosts(t, h)
	if _, ok := h.Metadata("api.example"); !ok {
		t.Fatal("failed logout discarded the cleanup pointer")
	}
	credentialKeyring = systemKeyring{}
	service, account, _ := h.credentialAddress("api.example", "a")
	if err := credentialKeyring.Delete(service, account); err != nil {
		t.Fatal(err)
	}
	h.Delete("api.example")
	if err := h.Save(); err != nil || len(reloadKeyringHosts(t, h).Names()) != 0 {
		t.Fatal("missing keyring credentials prevent logout recovery")
	}
}

func TestKeyringPayloadLimit(t *testing.T) {
	h := autoKeyringHosts(t)
	store := &faultKeyring{credentialStore: systemKeyring{}}
	credentialKeyring = store
	h.SetCredentials("api.example", HostEntry{OAuthToken: strings.Repeat("x", 2561)})
	if err := h.Save(); err != nil || h.CredentialStorage("api.example") != "file" || store.calls != 0 {
		t.Fatal("oversize auto credentials did not fall back before keyring access")
	}
	t.Setenv("LATHE_CREDENTIAL_STORAGE", "keyring")
	h.SetCredentials("api.example", HostEntry{OAuthToken: strings.Repeat("x", 2561)})
	if err := h.Save(); err == nil || store.calls != 0 {
		t.Fatal("forced keyring storage did not reject an oversize credential")
	}
}

func TestKeyringHeadlessReadAvoidsUnlockPrompt(t *testing.T) {
	h := keyringHosts(t)
	h.SetCredentials("api.example", HostEntry{OAuthToken: "session-token"})
	if err := h.Save(); err != nil {
		t.Fatal(err)
	}
	store := &faultKeyring{credentialStore: systemKeyring{}}
	credentialKeyring = store
	t.Setenv("LATHE_CREDENTIAL_STORAGE", "auto")
	t.Setenv("SSH_CONNECTION", "test-session")
	if _, ok := h.Get("api.example"); ok || store.calls != 0 {
		t.Fatal("headless credential reads accessed a potentially locked OS keyring")
	}
	h.Delete("api.example")
	if err := h.Save(); err == nil || store.calls != 0 {
		t.Fatal("headless logout accessed a potentially locked OS keyring")
	}
}
