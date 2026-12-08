package auth

import (
	"github.com/lathe-cli/lathe/pkg/config"
	"strings"
	"testing"
)

func TestHardeningLoginCommandInput(t *testing.T) {
	m := &config.Manifest{CLI: config.CLIInfo{Name: "hardening", ConfigDirEnv: "HARDENING_CONFIG", HostEnv: "HARDENING_HOST"}}
	config.Bind(m)
	t.Setenv("HARDENING_CONFIG", t.TempDir())
	root := newAuthRoot(m, "api.example")
	root.SetIn(strings.NewReader("command-input-token\n"))
	root.SetArgs([]string{"auth", "login", "--with-token", "--skip-validate"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	hosts, err := config.LoadHosts()
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := hosts.Get("api.example")
	if !ok || entry.OAuthToken != "command-input-token" {
		t.Fatal("login ignored the command input stream")
	}
}
