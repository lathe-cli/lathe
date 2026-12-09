package runtime_test

import (
	"errors"
	"testing"

	"github.com/spf13/cobra"

	"github.com/lathe-cli/lathe/pkg/config"
	"github.com/lathe-cli/lathe/pkg/runtime"
)

func TestExportedLoadHostOptionsContract(t *testing.T) {
	config.Bind(&config.Manifest{CLI: config.CLIInfo{Name: "demo", ConfigDir: "demo", ConfigDirEnv: "DEMO_HOSTOPTS_CONFIG_DIR", HostEnv: "DEMO_HOSTOPTS_HOST"}})
	t.Setenv("DEMO_HOSTOPTS_CONFIG_DIR", t.TempDir())

	newCmd := func(hostname string) *cobra.Command {
		root := &cobra.Command{Use: "demo"}
		root.PersistentFlags().String("hostname", "", "")
		root.PersistentFlags().Bool("insecure", false, "")
		if hostname != "" {
			if err := root.PersistentFlags().Set("hostname", hostname); err != nil {
				t.Fatal(err)
			}
		}
		return root
	}

	if _, _, err := runtime.LoadHostOptions(newCmd("")); !errors.Is(err, runtime.ErrNotAuthenticated) {
		t.Fatalf("unauthenticated LoadHostOptions error = %v, want ErrNotAuthenticated", err)
	}

	host, opts, err := runtime.TryLoadHostOptions(newCmd("api.example.com"))
	if err != nil || host != "api.example.com" || opts.Auth != nil {
		t.Fatalf("unconfigured TryLoadHostOptions = (%q, %+v, %v)", host, opts, err)
	}

	hosts, err := config.LoadHosts()
	if err != nil {
		t.Fatal(err)
	}
	hosts.Set("api.example.com", config.HostEntry{AuthType: "bearer", OAuthToken: "tok_test"})
	hosts.Select("api.example.com")
	if err := hosts.Save(); err != nil {
		t.Fatal(err)
	}

	host, opts, err = runtime.LoadHostOptions(newCmd(""))
	if err != nil || host != "api.example.com" || opts.Auth == nil {
		t.Fatalf("authenticated LoadHostOptions = (%q, %+v, %v)", host, opts, err)
	}

	host, opts, err = runtime.TryLoadHostOptions(newCmd(""))
	if err != nil || host != "api.example.com" || opts.Auth == nil {
		t.Fatalf("authenticated TryLoadHostOptions = (%q, %+v, %v)", host, opts, err)
	}
}
