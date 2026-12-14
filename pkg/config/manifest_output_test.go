package config

import (
	"strings"
	"testing"
)

func TestManifestOutputContract(t *testing.T) {
	for _, mode := range []string{"", "table", "json", "yaml", "yml", "raw", " JSON "} {
		t.Run(mode, func(t *testing.T) {
			m, err := Load([]byte("cli:\n  name: demo-cli.v2\n  default_output: '" + mode + "'\n"))
			if err != nil {
				t.Fatal(err)
			}
			want := strings.ToLower(strings.TrimSpace(mode))
			if want == "yml" {
				want = "yaml"
			}
			if m.CLI.DefaultOutput != want || m.CLI.OutputEnv() != "DEMO_CLI_V2_OUTPUT" {
				t.Fatalf("output=%q env=%q", m.CLI.DefaultOutput, m.CLI.OutputEnv())
			}
		})
	}
	for _, extra := range []string{
		"  default_output: csv\n",
		"  host_env: demo_output\n",
		"  config_dir_env: DEMO_OUTPUT\n",
		"contexts:\n  account:\n    env: DEMO_OUTPUT\n",
		"auth:\n  login:\n    type: oauth_pkce\n    issuer: https://issuer.example.com\n    client_id_env: DEMO_OUTPUT\n",
	} {
		t.Run(extra, func(t *testing.T) {
			if _, err := Load([]byte("cli:\n  name: demo\n" + extra)); err == nil {
				t.Fatal("conflicting output configuration accepted")
			}
		})
	}
}
