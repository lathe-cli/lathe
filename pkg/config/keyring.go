package config

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/zalando/go-keyring"
)

func init() {
	if testing.Testing() {
		keyring.MockInit()
	}
}

type storedHost struct {
	HostEntry         `yaml:",inline"`
	CredentialStorage string `yaml:"credential_storage,omitempty"`
	CredentialSlot    string `yaml:"credential_slot,omitempty"`
}

func (e storedHost) validate() error {
	if e.CredentialStorage == "" && e.CredentialSlot == "" || e.CredentialStorage == "file" && e.CredentialSlot == "" {
		return nil
	}
	if e.CredentialStorage == "keyring" && (e.CredentialSlot == "a" || e.CredentialSlot == "b") && secretsOf(e.HostEntry).empty() {
		return nil
	}
	return errors.New("invalid credential storage in hosts.yml")
}

type hostSecrets struct {
	Version      int    `json:"version"`
	Token        string `json:"token,omitempty"`
	RefreshToken string `json:"refresh_token,omitempty"`
	APIKey       string `json:"api_key,omitempty"`
	Password     string `json:"password,omitempty"`
	Nonce        string `json:"nonce,omitempty"`
}

func secretsOf(e HostEntry) hostSecrets {
	return hostSecrets{1, e.OAuthToken, e.OAuthRefreshToken, e.APIKey, e.BasicPassword, e.OAuthNonce}
}

func (s hostSecrets) empty() bool {
	return s.Token == "" && s.RefreshToken == "" && s.APIKey == "" && s.Password == "" && s.Nonce == ""
}

func (s hostSecrets) apply(e HostEntry) HostEntry {
	e.OAuthToken, e.OAuthRefreshToken, e.APIKey, e.BasicPassword, e.OAuthNonce = s.Token, s.RefreshToken, s.APIKey, s.Password, s.Nonce
	return e
}

type credentialStore interface {
	Get(string, string) (string, error)
	Set(string, string, string) error
	Delete(string, string) error
}

type systemKeyring struct{}

var credentialKeyring credentialStore = systemKeyring{}
var credentialMutex sync.Mutex

func (systemKeyring) Get(service, account string) (string, error) {
	credentialMutex.Lock()
	defer credentialMutex.Unlock()
	return keyring.Get(service, account)
}

func (systemKeyring) Set(service, account, value string) error {
	credentialMutex.Lock()
	defer credentialMutex.Unlock()
	return keyring.Set(service, account, value)
}

func (systemKeyring) Delete(service, account string) error {
	credentialMutex.Lock()
	defer credentialMutex.Unlock()
	return keyring.Delete(service, account)
}

func canonicalHostsPath(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	ancestor := filepath.Dir(absolute)
	suffix := []string{filepath.Base(absolute)}
	for {
		resolved, err := filepath.EvalSymlinks(ancestor)
		if err == nil {
			for i := len(suffix) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, suffix[i])
			}
			return resolved, nil
		}
		if !os.IsNotExist(err) || filepath.Dir(ancestor) == ancestor {
			return "", err
		}
		suffix = append(suffix, filepath.Base(ancestor))
		ancestor = filepath.Dir(ancestor)
	}
}

func (h *Hosts) credentialAddress(hostname, slot string) (string, string, error) {
	path, err := canonicalHostsPath(h.path)
	if err != nil {
		return "", "", err
	}
	return fmt.Sprintf("lathe:%x", sha256.Sum256([]byte(path))), fmt.Sprintf("%x:%s", sha256.Sum256([]byte(hostname)), slot), nil
}

func credentialMode(path string) (string, error) {
	mode := strings.TrimSpace(os.Getenv("LATHE_CREDENTIAL_STORAGE"))
	switch mode {
	case "file", "keyring":
		return mode, nil
	case "", "auto":
	default:
		return "", errors.New("LATHE_CREDENTIAL_STORAGE must be auto, file, or keyring")
	}
	boundMu.RLock()
	m := bound
	boundMu.RUnlock()
	if m == nil || os.Getenv(m.CLI.ConfigDirEnv) != "" {
		return "file", nil
	}
	if keyringSessionUnavailable() {
		return "file", nil
	}
	defaultPath, err := hostsPath()
	if err != nil {
		return "file", nil
	}
	actual, err := canonicalHostsPath(path)
	if err != nil {
		return "", err
	}
	want, err := canonicalHostsPath(defaultPath)
	if err != nil {
		return "", err
	}
	if actual != want {
		return "file", nil
	}
	return "auto", nil
}

func keyringSessionUnavailable() bool {
	for _, name := range []string{"CI", "SSH_CONNECTION", "SSH_TTY", "SSH_CLIENT"} {
		if os.Getenv(name) != "" {
			return true
		}
	}
	return runtime.GOOS == "linux" && (os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" || os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "")
}

func (h *Hosts) readCredential(hostname string, entry HostEntry) (HostEntry, error) {
	if strings.TrimSpace(os.Getenv("LATHE_CREDENTIAL_STORAGE")) != "keyring" && keyringSessionUnavailable() {
		return HostEntry{}, errors.New("OS keyring is disabled in this session; use LATHE_CREDENTIAL_STORAGE=keyring to access it")
	}
	service, account, err := h.credentialAddress(hostname, h.stored[hostname].CredentialSlot)
	if err != nil {
		return HostEntry{}, err
	}
	value, err := credentialKeyring.Get(service, account)
	if err != nil {
		return HostEntry{}, errors.New("OS keyring credential is unavailable; unlock the keyring or run auth login again")
	}
	var secret hostSecrets
	if json.Unmarshal([]byte(value), &secret) != nil || secret.Version != 1 {
		return HostEntry{}, errors.New("OS keyring credential is invalid; run auth login again")
	}
	return secret.apply(entry), nil
}

func (h *Hosts) Metadata(hostname string) (HostEntry, bool) {
	key := NormalizeHostname(hostname)
	e, ok := h.entries[key]
	if h.CredentialStorage(key) == "keyring" {
		e = (hostSecrets{}).apply(e)
	}
	return e, ok
}

func (h *Hosts) CredentialStorage(hostname string) string {
	if h.stored[NormalizeHostname(hostname)].CredentialStorage == "keyring" {
		return "keyring"
	}
	return "file"
}

func (h *Hosts) SetCredentials(hostname string, entry HostEntry) {
	h.Set(hostname, entry)
	if h.logins == nil {
		h.logins = map[string]bool{}
	}
	h.logins[NormalizeHostname(hostname)] = true
}

func (h *Hosts) SetMetadata(hostname string, entry HostEntry) {
	key := NormalizeHostname(hostname)
	previous, ok := h.entries[key]
	if !ok {
		h.invalidSet = true
		return
	}
	h.entries[key] = secretsOf(previous).apply(entry)
}
