package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHardeningStaleSnapshots(t *testing.T) {
	for _, kind := range []string{"hosts", "snips"} {
		t.Run(kind, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), kind+".yml")
			if kind == "hosts" {
				first, _ := loadHostsPath(path)
				stale, _ := loadHostsPath(path)
				first.Set("api.example.com", HostEntry{OAuthToken: "new"})
				if err := first.Save(); err != nil {
					t.Fatal(err)
				}
				stale.Set("old.example.com", HostEntry{})
				if err := stale.Save(); err == nil {
					t.Fatal("stale hosts overwrote new credentials")
				}
				first.Set("second.example.com", HostEntry{})
				if err := first.Save(); err != nil {
					t.Fatal(err)
				}
			} else {
				first, _ := loadSnipsPath(path)
				stale, _ := loadSnipsPath(path)
				_ = first.Set("new", SnipEntry{Command: "new"})
				if err := first.Save(); err != nil {
					t.Fatal(err)
				}
				_ = stale.Set("old", SnipEntry{Command: "old"})
				if err := stale.Save(); err == nil {
					t.Fatal("stale snips overwrote new command")
				}
				_ = first.Set("second", SnipEntry{Command: "second"})
				if err := first.Save(); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestHardeningDeleteLegacyHost(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hosts.yml")
	if err := os.WriteFile(path, []byte("'bad?host': {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	h, err := loadHostsPath(path)
	if err != nil {
		t.Fatal(err)
	}
	if !h.Delete("bad?host") {
		t.Fatal("legacy host cannot be deleted")
	}
}

func TestHardeningConcurrentSnapshotSaves(t *testing.T) {
	for _, kind := range []string{"hosts", "snips"} {
		t.Run(kind, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), kind+".yml")
			start := make(chan struct{})
			results := make(chan error, 2)
			if kind == "hosts" {
				first, _ := loadHostsPath(path)
				second, _ := loadHostsPath(path)
				first.Set("first.example", HostEntry{OAuthToken: "first"})
				second.Set("second.example", HostEntry{OAuthToken: "second"})
				for _, h := range []*Hosts{first, second} {
					go func() { <-start; results <- h.Save() }()
				}
			} else {
				first, _ := loadSnipsPath(path)
				second, _ := loadSnipsPath(path)
				_ = first.Set("first", SnipEntry{Command: "first"})
				_ = second.Set("second", SnipEntry{Command: "second"})
				for _, s := range []*Snips{first, second} {
					go func() { <-start; results <- s.Save() }()
				}
			}
			close(start)
			successes := 0
			for range 2 {
				if err := <-results; err == nil {
					successes++
				}
			}
			if successes != 1 {
				t.Fatalf("concurrent snapshot saves succeeded %d times", successes)
			}
		})
	}
}

func TestHardeningSnapshotContentConflict(t *testing.T) {
	for _, kind := range []string{"hosts", "snips"} {
		t.Run(kind, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), kind+".yml")
			initial := "api.example: {oauth_token: first}\n"
			if kind == "snips" {
				initial = "run: {command: first}\n"
			}
			if err := os.WriteFile(path, []byte(initial), 0600); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			var save func() error
			if kind == "hosts" {
				h, err := loadHostsPath(path)
				if err != nil {
					t.Fatal(err)
				}
				save = h.Save
			} else {
				s, err := loadSnipsPath(path)
				if err != nil {
					t.Fatal(err)
				}
				save = s.Save
			}
			changed := strings.ReplaceAll(initial, "first", "other")
			if err := os.WriteFile(path, []byte(changed), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
				t.Fatal(err)
			}
			if err := save(); err == nil {
				t.Fatal("content change with identical metadata was overwritten")
			}
			data, err := os.ReadFile(path)
			if err != nil || string(data) != changed {
				t.Fatalf("external update lost: %s, %v", data, err)
			}
		})
	}
}

func TestHardeningParseHostname(t *testing.T) {
	for raw, want := range map[string]string{
		"HTTPS://API.Example.COM:443/":    "api.example.com",
		"HTTP://API.Example.COM:80/":      "http://api.example.com",
		"localhost:8080":                  "localhost:8080",
		"https://[::1]:443":               "[::1]",
		"https://api.example/api/v1/":     "api.example/api/v1",
		"http://127.0.0.1:8787/api":       "http://127.0.0.1:8787/api",
		"https://api.mosoo.ai:443/api/v2": "api.mosoo.ai/api/v2",
	} {
		got, err := ParseHostname(raw)
		if err != nil || got != want {
			t.Fatalf("ParseHostname(%q) = %q, %v", raw, got, err)
		}
	}
	for _, raw := range []string{"", "https://api.example///", "https://api.example/a//b", "https://api.example/../secret", "https://api.example/./v1", "https://api.example/%2e%2e/secret", "https://api.example/v1%3Fsecret=key", "https://api.example/v1%23frag", "https://api.example/%252e%252e/admin", "https://api.example/v1\u202e", "https://user:secret@api.example", "api.example?secret=key", "api.example#fragment", "bad_host", "-bad.example"} {
		_, err := ParseHostname(raw)
		if err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatalf("invalid hostname did not fail safely: %q", raw)
		}
	}
}
