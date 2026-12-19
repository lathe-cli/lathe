package config

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gofrs/flock"
	"gopkg.in/yaml.v3"
)

func NormalizeHostname(s string) string {
	h := strings.TrimSpace(s)
	if h == "" || strings.ContainsAny(h, "?#") {
		return ""
	}
	if !strings.Contains(h, "://") {
		h = "https://" + h
	}
	u, err := url.Parse(h)
	if err != nil || u.User != nil || u.Opaque != "" || u.Hostname() == "" {
		return ""
	}
	u.Scheme = strings.ToLower(u.Scheme)
	if u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	host := strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, u.Hostname())
	if strings.Contains(host, ":") {
		if net.ParseIP(host) == nil {
			return ""
		}
		host = "[" + host + "]"
	}
	port := u.Port()
	if strings.HasSuffix(u.Host, ":") {
		return ""
	}
	if port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return ""
		}
		port = strconv.Itoa(n)
	}
	if port != "" && (u.Scheme != "https" || port != "443") && (u.Scheme != "http" || port != "80") {
		host += ":" + port
	}
	u.Host = host
	out := strings.TrimRight(u.String(), "/")
	if u.Scheme == "https" {
		return strings.TrimPrefix(out, "https://")
	}
	return out
}

func ParseHostname(raw string) (string, error) {
	normalized := NormalizeHostname(raw)
	invalid := errors.New("invalid hostname: use an HTTP or HTTPS host without credentials, a query, a fragment, or relative path segments")
	if normalized == "" {
		return "", invalid
	}
	value := strings.TrimSpace(raw)
	if !strings.Contains(value, "://") {
		value = "https://" + value
	}
	u, err := url.Parse(value)
	if err != nil || !validHostnamePath(u) {
		return "", invalid
	}
	host := strings.ToLower(u.Hostname())
	if net.ParseIP(host) == nil {
		if len(host) > 253 {
			return "", invalid
		}
		for _, label := range strings.Split(strings.TrimSuffix(host, "."), ".") {
			if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
				return "", invalid
			}
			for _, r := range label {
				if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
					return "", invalid
				}
			}
		}
	}
	return normalized, nil
}

func validHostnamePath(u *url.URL) bool {
	if u.RawPath != "" || u.EscapedPath() != u.Path {
		return false
	}
	if u.Path == "" || u.Path == "/" {
		return true
	}
	if strings.ContainsAny(u.Path, "%?#\\") {
		return false
	}
	for _, r := range u.Path {
		if r < 0x21 || r > 0x7e {
			return false
		}
	}
	trimmed := strings.TrimSuffix(u.Path, "/")
	if !strings.HasPrefix(trimmed, "/") || trimmed == "" || strings.Contains(trimmed, "//") {
		return false
	}
	for _, seg := range strings.Split(trimmed[1:], "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

type fileSnapshot struct {
	exists   bool
	size     int64
	modified time.Time
	digest   [sha256.Size]byte
}

func readSnapshot(path string) ([]byte, fileSnapshot, error) {
	file, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil, fileSnapshot{}, nil
	}
	if err != nil {
		return nil, fileSnapshot{}, err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(file)
	if err != nil {
		return nil, fileSnapshot{}, err
	}
	info, err := file.Stat()
	if err != nil {
		return nil, fileSnapshot{}, err
	}
	return data, fileSnapshot{exists: true, size: info.Size(), modified: info.ModTime(), digest: sha256.Sum256(data)}, nil
}

func saveSnapshot(path string, data []byte, snapshot *fileSnapshot) error {
	_, current, err := readSnapshot(path)
	if err != nil {
		return err
	}
	if current != *snapshot {
		return errors.New("configuration changed since it was loaded. Load it again before saving")
	}
	if err := writeFileAtomic(path, data); err != nil {
		return err
	}
	_, updated, err := readSnapshot(path)
	if err != nil {
		return err
	}
	if updated.digest != sha256.Sum256(data) {
		return errors.New("configuration changed during save. Load it again before saving")
	}
	*snapshot = updated
	return nil
}

func WithHostRefreshLock(ctx context.Context, hostname string, refresh func() error) error {
	normalized := NormalizeHostname(hostname)
	if normalized == "" {
		return errors.New("invalid hostname")
	}
	dir, err := configDir()
	if err != nil {
		return err
	}
	digest := sha256.Sum256([]byte(normalized))
	return withFileLock(ctx, filepath.Join(dir, fmt.Sprintf("hosts.refresh.%x", digest[:16])), refresh)
}

type HostEntry struct {
	AuthType          string            `yaml:"auth_type,omitempty"`
	LoginType         string            `yaml:"login_type,omitempty"`
	LoginProvider     string            `yaml:"login_provider,omitempty"`
	User              string            `yaml:"user,omitempty"`
	OAuthToken        string            `yaml:"oauth_token,omitempty"`
	OAuthRefreshToken string            `yaml:"oauth_refresh_token,omitempty"`
	OAuthExpiresAt    int64             `yaml:"oauth_expires_at,omitempty"`
	OAuthIssuer       string            `yaml:"oauth_issuer,omitempty"`
	OAuthClientID     string            `yaml:"oauth_client_id,omitempty"`
	OAuthSubject      string            `yaml:"oauth_subject,omitempty"`
	OAuthNonce        string            `yaml:"oauth_nonce,omitempty"`
	APIKey            string            `yaml:"api_key,omitempty"`
	APIKeyHeader      string            `yaml:"api_key_header,omitempty"`
	BasicUser         string            `yaml:"basic_user,omitempty"`
	BasicPassword     string            `yaml:"basic_password,omitempty"`
	CloudflareAccess  bool              `yaml:"cloudflare_access,omitempty"`
	Insecure          bool              `yaml:"insecure,omitempty"`
	Selected          bool              `yaml:"selected,omitempty"`
	Contexts          map[string]string `yaml:"contexts,omitempty"`
}

type Hosts struct {
	entries    map[string]HostEntry
	path       string
	lockHeld   *atomic.Bool
	snapshot   fileSnapshot
	invalidSet bool
	stored     map[string]storedHost
	changed    map[string]bool
	logins     map[string]bool
}

func configDir() (string, error) {
	m := Active().CLI
	m.ConfigDir = strings.TrimSpace(m.ConfigDir)
	if m.ConfigDir == "" {
		m.ConfigDir = strings.TrimSpace(m.Name)
	}
	if err := validateConfigDir(m.ConfigDir); err != nil {
		return "", err
	}
	if v := os.Getenv(m.ConfigDirEnv); v != "" {
		return v, nil
	}
	if v := os.Getenv("XDG_CONFIG_HOME"); v != "" {
		return filepath.Join(v, m.ConfigDir), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", m.ConfigDir), nil
}

func hostsPath() (string, error) {
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "hosts.yml"), nil
}

func LoadHosts() (*Hosts, error) {
	p, err := hostsPath()
	if err != nil {
		return nil, err
	}
	return loadHostsPath(p)
}

func loadHostsPath(p string) (*Hosts, error) {
	h := &Hosts{entries: map[string]HostEntry{}, path: p}
	data, snapshot, err := readSnapshot(p)
	if err != nil {
		return nil, err
	}
	h.snapshot = snapshot
	raw := map[string]storedHost{}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parse %s: %w", p, err)
	}
	for k, v := range raw {
		norm := NormalizeHostname(k)
		if norm == "" {
			norm = k
		}
		if _, exists := h.entries[norm]; exists {
			return nil, fmt.Errorf("multiple host entries normalize to %q; remove duplicate entries from hosts.yml", norm)
		}
		if err := v.validate(); err != nil {
			return nil, err
		}
		h.entries[norm] = v.HostEntry
		if h.stored == nil {
			h.stored = map[string]storedHost{}
		}
		h.stored[norm] = v
	}
	return h, nil
}

func (h *Hosts) Set(hostname string, e HostEntry) {
	key := NormalizeHostname(hostname)
	if key == "" {
		h.invalidSet = true
		return
	}
	if h.entries == nil {
		h.entries = map[string]HostEntry{}
	}
	h.entries[key] = e
	if h.changed == nil {
		h.changed = map[string]bool{}
	}
	h.changed[key] = true
}

func (h *Hosts) Get(hostname string) (HostEntry, bool) {
	key := NormalizeHostname(hostname)
	e, ok := h.entries[key]
	if !ok || h.changed[key] || h.stored[key].CredentialStorage != "keyring" {
		return e, ok
	}
	var loaded HostEntry
	read := func() error {
		current := h
		if h.lockHeld == nil || !h.lockHeld.Load() {
			var err error
			current, err = loadHostsPath(h.path)
			if err != nil {
				return err
			}
		}
		entry, exists := current.entries[key]
		if !exists {
			return errors.New("host credentials were removed")
		}
		if current.stored[key].CredentialStorage != "keyring" {
			loaded = entry
			return nil
		}
		var err error
		loaded, err = current.readCredential(key, entry)
		return err
	}
	var err error
	if h.lockHeld != nil && h.lockHeld.Load() {
		err = read()
	} else {
		err = withFileLock(context.Background(), h.path, read)
	}
	return loaded, err == nil
}

func (h *Hosts) Delete(hostname string) bool {
	k := NormalizeHostname(hostname)
	if k == "" {
		k = hostname
	}
	if _, ok := h.entries[k]; !ok {
		return false
	}
	delete(h.entries, k)
	return true
}

func entryNames[T any](entries map[string]T) []string {
	out := make([]string, 0, len(entries))
	for k := range entries {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (h *Hosts) Names() []string {
	return entryNames(h.entries)
}

func (h *Hosts) Selected() string {
	for _, name := range h.Names() {
		if h.entries[name].Selected {
			return name
		}
	}
	return ""
}

func (h *Hosts) Select(hostname string) {
	k := NormalizeHostname(hostname)
	for name, e := range h.entries {
		e.Selected = name == k
		h.entries[name] = e
	}
}

func (h *Hosts) Save() error {
	return saveWithLock(h.path, h.lockHeld, h.saveAtomic)
}

func (h *Hosts) setMutationLock(held *atomic.Bool) { h.lockHeld = held }

func MutateHosts(ctx context.Context, mutate func(*Hosts) error) error {
	return mutateConfig(ctx, hostsPath, loadHostsPath, mutate)
}

func saveWithLock(path string, held *atomic.Bool, save func() error) error {
	if path == "" || held != nil && held.Load() {
		return save()
	}
	return withFileLock(context.Background(), path, save)
}

type mutableConfig interface {
	setMutationLock(*atomic.Bool)
	saveAtomic() error
}

func mutateConfig[T mutableConfig](ctx context.Context, path func() (string, error), load func(string) (T, error), mutate func(T) error) error {
	p, err := path()
	if err != nil {
		return err
	}
	return withFileLock(ctx, p, func() error {
		file, err := load(p)
		if err != nil {
			return err
		}
		held := new(atomic.Bool)
		file.setMutationLock(held)
		held.Store(true)
		defer held.Store(false)
		if err := mutate(file); err != nil {
			return err
		}
		return file.saveAtomic()
	})
}

func withFileLock(ctx context.Context, p string, fn func() error) error {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
	}
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	fileLock := flock.New(p+".lock", flock.SetPermissions(0o600))
	locked, err := fileLock.TryLockContext(ctx, 25*time.Millisecond)
	if err != nil {
		return fmt.Errorf("lock %s: %w", p, err)
	}
	if !locked {
		if err := ctx.Err(); err != nil {
			return err
		}
		return fmt.Errorf("lock %s: unavailable", p)
	}
	defer func() { _ = fileLock.Unlock() }()
	return fn()
}

func (h *Hosts) saveAtomic() error {
	if _, exists := h.entries[""]; exists || h.invalidSet {
		return fmt.Errorf("invalid hostname: cannot save an empty host key")
	}
	return h.saveCredentials()
}

func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return replaceFile(tmpPath, path)
}
