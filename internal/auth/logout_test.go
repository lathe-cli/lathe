package auth

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/lathe-cli/lathe/internal/testutil"
	"github.com/lathe-cli/lathe/pkg/config"
	"github.com/lathe-cli/lathe/pkg/runtime"
)

func TestLogoutUsesHostEnvOverSelectedHost(t *testing.T) {
	m := &config.Manifest{CLI: config.CLIInfo{Name: "demo", ConfigDir: "demo", ConfigDirEnv: "DEMO_CONFIG_DIR", HostEnv: "DEMO_HOST"}}
	config.Bind(m)
	t.Setenv("DEMO_CONFIG_DIR", t.TempDir())
	t.Setenv("DEMO_HOST", "staging.example.com")

	hosts, err := config.LoadHosts()
	testutil.Require(t, err == nil, "LoadHosts: %v", err)
	hosts.Set("prod.example.com", config.HostEntry{AuthType: "bearer", OAuthToken: "prod-token"})
	hosts.Set("staging.example.com", config.HostEntry{AuthType: "bearer", OAuthToken: "staging-token"})
	hosts.Select("prod.example.com")
	testutil.NoError(t, hosts.Save())

	root := newAuthRoot(m, "")
	var stderr bytes.Buffer
	root.SetErr(&stderr)
	root.SetArgs([]string{"auth", "logout"})
	testutil.NoError(t, root.Execute())

	hosts, err = config.LoadHosts()
	testutil.Require(t, err == nil, "LoadHosts: %v", err)
	if _, ok := hosts.Metadata("staging.example.com"); ok {
		t.Fatal("host from HostEnv was not removed")
	}
	if _, ok := hosts.Metadata("prod.example.com"); !ok {
		t.Fatal("selected host was unexpectedly removed")
	}
	testutil.Check(t, hosts.Selected() == "prod.example.com", "selected = %q, want prod.example.com", hosts.Selected())
	testutil.Check(t, strings.Contains(stderr.String(), "staging.example.com"), "stderr = %q", stderr.String())
}

func TestLogoutHostResolutionEdgeCases(t *testing.T) {
	setup := func(t *testing.T, selectProd bool) *config.Manifest {
		t.Helper()
		m := &config.Manifest{CLI: config.CLIInfo{Name: "demo", ConfigDir: "demo", ConfigDirEnv: "DEMO_CONFIG_DIR", HostEnv: "DEMO_HOST"}}
		config.Bind(m)
		t.Setenv("DEMO_CONFIG_DIR", t.TempDir())
		hosts, err := config.LoadHosts()
		testutil.Require(t, err == nil, "LoadHosts: %v", err)
		hosts.Set("prod.example.com", config.HostEntry{AuthType: "bearer", OAuthToken: "prod-token"})
		hosts.Set("staging.example.com", config.HostEntry{AuthType: "bearer", OAuthToken: "staging-token"})
		if selectProd {
			hosts.Select("prod.example.com")
		}
		testutil.NoError(t, hosts.Save())
		return m
	}

	t.Run("explicit empty hostname flag", func(t *testing.T) {
		m := setup(t, true)
		root := newAuthRoot(m, "")
		root.SetArgs([]string{"auth", "logout", "--hostname="})
		err := root.Execute()
		testutil.Require(t, err != nil, "expected error for explicit empty --hostname")
		testutil.Check(t, runtime.ClassifyError(err).Code == runtime.CodeUsage, "code = %q, want %q", runtime.ClassifyError(err).Code, runtime.CodeUsage)
		hosts, loadErr := config.LoadHosts()
		testutil.Require(t, loadErr == nil, "LoadHosts: %v", loadErr)
		_, prodOK := hosts.Metadata("prod.example.com")
		_, stagingOK := hosts.Metadata("staging.example.com")
		testutil.Require(t, prodOK && stagingOK, "hosts were mutated on invalid --hostname")
	})

	t.Run("explicit empty host env", func(t *testing.T) {
		m := setup(t, true)
		t.Setenv("DEMO_HOST", "")
		root := newAuthRoot(m, "")
		root.SetArgs([]string{"auth", "logout"})
		err := root.Execute()
		testutil.Require(t, err != nil, "expected error for empty HostEnv")
		testutil.Check(t, runtime.ClassifyError(err).Code == runtime.CodeUsage, "code = %q, want %q", runtime.ClassifyError(err).Code, runtime.CodeUsage)
		hosts, loadErr := config.LoadHosts()
		testutil.Require(t, loadErr == nil, "LoadHosts: %v", loadErr)
		_, prodOK := hosts.Metadata("prod.example.com")
		testutil.Require(t, prodOK, "selected host was removed when HostEnv was empty")
	})

	t.Run("flag overrides host env and normalizes hostname", func(t *testing.T) {
		m := setup(t, true)
		t.Setenv("DEMO_HOST", "prod.example.com")
		root := newAuthRoot(m, "")
		var stderr bytes.Buffer
		root.SetErr(&stderr)
		root.SetArgs([]string{"auth", "logout", "--hostname", "https://Staging.Example.com/"})
		testutil.NoError(t, root.Execute())
		hosts, loadErr := config.LoadHosts()
		testutil.Require(t, loadErr == nil, "LoadHosts: %v", loadErr)
		_, prodOK := hosts.Metadata("prod.example.com")
		_, stagingOK := hosts.Metadata("staging.example.com")
		testutil.Require(t, prodOK && !stagingOK, "prodOK=%t stagingOK=%t", prodOK, stagingOK)
		testutil.Check(t, strings.Contains(stderr.String(), "Logged out of staging.example.com"), "stderr = %q", stderr.String())
	})

	t.Run("ambiguous multi-host preserves usage fault", func(t *testing.T) {
		m := setup(t, false)
		root := newAuthRoot(m, "")
		root.SetArgs([]string{"auth", "logout"})
		err := root.Execute()
		testutil.Require(t, err != nil, "expected usage fault for ambiguous multi-host")
		le := runtime.ClassifyError(err)
		testutil.Check(t, le.Code == runtime.CodeUsage && le.ExitCode == runtime.ExitUsage, "code=%q exit=%d", le.Code, le.ExitCode)
	})

	t.Run("unauthenticated host from env", func(t *testing.T) {
		m := setup(t, true)
		t.Setenv("DEMO_HOST", "missing.example.com")
		root := newAuthRoot(m, "")
		root.SetArgs([]string{"auth", "logout"})
		err := root.Execute()
		testutil.Require(t, errors.Is(err, runtime.ErrNotAuthenticated), "err = %v, want ErrNotAuthenticated", err)
		hosts, loadErr := config.LoadHosts()
		testutil.Require(t, loadErr == nil, "LoadHosts: %v", loadErr)
		_, prodOK := hosts.Metadata("prod.example.com")
		testutil.Require(t, prodOK, "selected host was removed when HostEnv pointed to missing host")
	})
}
