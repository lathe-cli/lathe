package auth

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lathe-cli/lathe/pkg/config"
	"github.com/zalando/go-keyring"
)

func TestAuthKeyringLifecycle(t *testing.T) {
	for _, authType := range []string{"bearer", "apikey", "basic"} {
		t.Run(authType, func(t *testing.T) {
			keyring.MockInit()
			t.Setenv("LATHE_CREDENTIAL_STORAGE", "keyring")
			dir := t.TempDir()
			t.Setenv("DEMO_CONFIG_DIR", dir)
			m, err := config.Load([]byte("cli: {name: demo}"))
			if err != nil {
				t.Fatal(err)
			}
			config.Bind(m)
			root := newAuthRoot(m, "api.example")
			args := []string{"auth", "login", "--auth-type", authType, "--skip-validate"}
			input := "private-login-credential\n"
			if authType == "basic" {
				input = "username\n" + input
			} else {
				args = append(args, "--with-token")
			}
			root.SetIn(strings.NewReader(input))
			root.SetArgs(args)
			if err := root.Execute(); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(dir, "hosts.yml"))
			if err != nil || strings.Contains(string(data), "private-login-credential") {
				t.Fatal("login exposed a plaintext credential")
			}
			keyring.MockInitWithError(errors.New("keyring is locked"))
			root = newAuthRoot(m, "api.example")
			var output bytes.Buffer
			root.SetOut(&output)
			root.SetArgs([]string{"auth", "status", "--output", "json"})
			if err := root.Execute(); err != nil {
				t.Fatal("status requires an unlocked keyring")
			}
			var status authStatus
			if json.Unmarshal(output.Bytes(), &status) != nil || len(status.Hosts) != 1 || status.Hosts[0].CredentialStorage != "keyring" || status.Hosts[0].Auth != authType {
				t.Fatal("status lost authentication metadata")
			}
			root = newAuthRoot(m, "api.example")
			root.SetArgs([]string{"auth", "use", "api.example"})
			if err := root.Execute(); err != nil {
				t.Fatal("host selection requires an unlocked keyring")
			}
			root = newAuthRoot(m, "api.example")
			root.SetArgs([]string{"auth", "logout"})
			if err := root.Execute(); err == nil {
				t.Fatal("logout hid a keyring deletion failure")
			}
			keyring.MockInit()
			root = newAuthRoot(m, "api.example")
			root.SetArgs([]string{"auth", "logout"})
			if err := root.Execute(); err != nil {
				t.Fatal("logout cannot recover from a missing keyring item")
			}
			hosts, err := config.LoadHosts()
			if err != nil || len(hosts.Names()) != 0 {
				t.Fatal("logout left authentication metadata")
			}
		})
	}
}
