package auth

import (
	"fmt"
	"io"
	"os"

	"github.com/lathe-cli/lathe/pkg/config"
	"github.com/lathe-cli/lathe/pkg/runtime"
	"github.com/spf13/cobra"
)

func NewCommand(m *config.Manifest) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "auth",
		Short: fmt.Sprintf("Authenticate %s with a host", m.CLI.Name),
		Args:  runtime.UsageSubcommands,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}
	cmd.AddCommand(newLogin(m), newStatus(), newLogout(), newUse())
	if len(m.Contexts) > 0 {
		cmd.AddCommand(newContextCommand(m))
	}
	return cmd
}

func NewHiddenLoginCommand(m *config.Manifest) *cobra.Command {
	cmd := newLogin(m)
	cmd.Hidden = true
	return cmd
}

func rootString(cmd *cobra.Command, name string) string {
	v, _ := cmd.Root().PersistentFlags().GetString(name)
	return v
}

func rootBool(cmd *cobra.Command, name string) bool {
	v, _ := cmd.Root().PersistentFlags().GetBool(name)
	return v
}

type authStatus struct {
	Hostname string           `json:"hostname,omitempty"`
	Source   string           `json:"source,omitempty"`
	Selected string           `json:"selected,omitempty"`
	Hosts    []authStatusHost `json:"hosts"`
}

type authStatusHost struct {
	Insecure          bool   `json:"insecure,omitempty" yaml:"insecure,omitempty"`
	Hostname          string `json:"hostname"`
	CloudflareAccess  bool   `json:"cloudflare_access,omitempty"`
	User              string `json:"user,omitempty"`
	Auth              string `json:"auth"`
	CredentialStorage string `json:"credential_storage"`
}

func newStatus() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "status",
		Short: "View authentication status",
		Args:  runtime.UsageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validateContextOutput(cmd); err != nil {
				return runtime.NewOperationalError(runtime.StageLocal, "cannot read authentication configuration", "inspect hosts.yml and its permissions", err)
			}
			hostname := rootString(cmd, "hostname")
			hosts, err := config.LoadHosts()
			if err != nil {
				return runtime.NewOperationalError(runtime.StageLocal, "cannot read authentication configuration", "inspect hosts.yml and its permissions", err)
			}
			names := hosts.Names()
			if len(names) == 0 {
				return runtime.NewNotAuthenticatedError()
			}
			if hostname != "" {
				if _, ok := hosts.Metadata(hostname); !ok {
					return runtime.NewNotAuthenticatedError()
				}
				names = []string{config.NormalizeHostname(hostname)}
			}
			res, _ := runtime.ResolveHostWithSource(cmd)
			selected := hosts.Selected()

			out := authStatus{
				Hostname: res.Hostname,
				Source:   res.Source,
				Selected: selected,
				Hosts:    make([]authStatusHost, 0, len(names)),
			}
			for _, n := range names {
				e, _ := hosts.Metadata(n)
				out.Hosts = append(out.Hosts, authStatusHost{Hostname: n, User: e.User, Auth: authTypeLabel(e), CloudflareAccess: e.CloudflareAccess, Insecure: e.Insecure, CredentialStorage: hosts.CredentialStorage(n)})
			}

			if format, _ := runtime.OutputMode(cmd, true); format != "table" {
				return writeContextOutput(cmd, out, runtime.OutputHints{
					ListPath:       "hosts",
					DefaultColumns: []string{"hostname", "user", "auth"},
				})
			}
			w := cmd.OutOrStdout()
			for _, n := range names {
				e, _ := hosts.Metadata(n)
				printStatus(w, n, e, n == selected, hosts.CredentialStorage(n))
			}
			return nil
		},
	}
	cmd.Flags().Bool("json", false, "Emit authentication status JSON")
	return cmd
}

func resolveLogoutHost(cmd *cobra.Command) (string, error) {
	if h, _ := cmd.Root().PersistentFlags().GetString("hostname"); h != "" || cmd.Root().PersistentFlags().Changed("hostname") {
		parsed, err := config.ParseHostname(h)
		if err != nil {
			return "", runtime.InvalidHostname(cmd)
		}
		return parsed, nil
	}
	if envName := config.Active().CLI.HostEnv; envName != "" {
		if h, present := os.LookupEnv(envName); present {
			parsed, err := config.ParseHostname(h)
			if err != nil {
				return "", runtime.InvalidHostname(cmd)
			}
			return parsed, nil
		}
	}
	return "", nil
}

func newLogout() *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Remove authentication for a host",
		Args:  runtime.UsageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, args []string) error {
			hostname, err := resolveLogoutHost(cmd)
			if err != nil {
				return err
			}
			hosts, err := config.LoadHosts()
			if err != nil {
				return err
			}
			names := hosts.Names()
			if len(names) == 0 {
				return runtime.NewNotAuthenticatedError()
			}
			if hostname == "" {
				if selected := hosts.Selected(); selected != "" {
					hostname = selected
				} else if len(names) == 1 {
					hostname = names[0]
				} else {
					return runtime.NewUsageFault(cmd, "multiple hosts are configured and no host is selected", "select a host with `auth use <host>` or pass --hostname")
				}
			}
			if _, ok := hosts.Metadata(hostname); !ok {
				return runtime.NewNotAuthenticatedError()
			}
			if err := config.MutateHosts(cmd.Context(), func(hosts *config.Hosts) error {
				if !hosts.Delete(hostname) {
					return runtime.NewNotAuthenticatedError()
				}
				return nil
			}); err != nil {
				return err
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "✓ Logged out of %s\n", hostname)
			return nil
		},
	}
}

func authTypeLabel(e config.HostEntry) string {
	if e.AuthType == "" {
		return "bearer"
	}
	return e.AuthType
}

func printStatus(w io.Writer, hostname string, e config.HostEntry, selected bool, storage string) {
	user := e.User
	if user == "" {
		user = fmt.Sprintf("(unknown — run `%s auth login` to validate)", config.Active().CLI.Name)
	}
	marker := ""
	if selected {
		marker = " (selected)"
	}
	credential := maskedCredential(e)
	if storage == "keyring" {
		credential = "**** (OS keyring)"
	}
	fmt.Fprintf(w, "%s%s\n  ✓ Logged in as %s\n  ✓ Auth: %s\n  ✓ Credential: %s\n", hostname, marker, user, authTypeLabel(e), credential)
	if e.Insecure {
		fmt.Fprintln(w, "  Warning: TLS certificate verification is disabled for this host.")
	}
	if e.CloudflareAccess {
		fmt.Fprintln(w, "  ✓ Cloudflare Access: enabled (token not checked)")
	}
	if e.LoginType != "" {
		loginLabel := e.LoginType
		if e.LoginProvider != "" {
			loginLabel += " (" + e.LoginProvider + ")"
		}
		fmt.Fprintf(w, "  ✓ Login: %s\n", loginLabel)
	}
}

func maskedCredential(e config.HostEntry) string {
	switch e.AuthType {
	case "apikey":
		return maskToken(e.APIKey)
	case "basic":
		return e.BasicUser + ":****"
	default:
		return maskToken(e.OAuthToken)
	}
}

func maskToken(t string) string {
	if len(t) <= 8 {
		return "****"
	}
	return "****" + t[len(t)-4:]
}
