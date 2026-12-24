package runtime

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lathe-cli/lathe/pkg/config"
)

// ErrNotAuthenticated is the sentinel returned when no host is configured
// and none is selected via --hostname / $<HostEnv>. main.go maps this to
// exit code 4 via errors.Is. The user-facing wording is rendered by
// NewNotAuthenticatedError using the bound manifest.
var ErrNotAuthenticated = errors.New("not authenticated")

const (
	HostSourceFlag           = "flag"
	HostSourceEnv            = "env"
	HostSourceSelected       = "selected"
	HostSourceCodegenDefault = "codegen-default"
	HostSourceUnique         = "unique"
)

type HostResolution struct {
	Hostname  string
	Source    string
	Ambiguous bool
}

// NewNotAuthenticatedError renders the "no host configured" message using
// the bound manifest and wraps ErrNotAuthenticated so errors.Is still works.
func NewNotAuthenticatedError() error {
	name := config.Active().CLI.Name
	return fmt.Errorf("not logged in to any %s host; run `%s auth login` to authenticate: %w", name, name, ErrNotAuthenticated)
}

func ResolveHost(cmd *cobra.Command) (string, error) {
	res, err := resolveHost(cmd, "")
	return res.Hostname, err
}

func ResolveHostWithSource(cmd *cobra.Command) (HostResolution, error) {
	return resolveHost(cmd, "")
}

func resolveHost(cmd *cobra.Command, defaultHostname string) (HostResolution, error) {
	hosts, err := config.LoadHosts()
	if err != nil {
		return HostResolution{}, err
	}
	return resolveHostFrom(cmd, hosts, defaultHostname)
}

func resolveHostFrom(cmd *cobra.Command, hosts *config.Hosts, defaultHostname string) (HostResolution, error) {
	cli := config.Active().CLI

	if h, _ := cmd.Root().PersistentFlags().GetString("hostname"); h != "" || cmd.Root().PersistentFlags().Changed("hostname") {
		parsed, err := config.ParseHostname(h)
		if err != nil {
			return HostResolution{}, InvalidHostname(cmd)
		}
		return HostResolution{Hostname: parsed, Source: HostSourceFlag}, nil
	}
	if h, present := os.LookupEnv(cli.HostEnv); present {
		parsed, err := config.ParseHostname(h)
		if err != nil {
			return HostResolution{}, InvalidHostname(cmd)
		}
		return HostResolution{Hostname: parsed, Source: HostSourceEnv}, nil
	}
	return resolveConfiguredHost(hosts, defaultHostname)
}

func resolveConfiguredHost(hosts *config.Hosts, defaultHostname string) (HostResolution, error) {
	names := hosts.Names()
	ambiguous := len(names) > 1
	if selected := hosts.Selected(); selected != "" {
		return HostResolution{Hostname: selected, Source: HostSourceSelected, Ambiguous: ambiguous}, nil
	}
	if defaultHostname = config.NormalizeHostname(defaultHostname); defaultHostname != "" {
		return HostResolution{Hostname: defaultHostname, Source: HostSourceCodegenDefault, Ambiguous: ambiguous}, nil
	}
	switch len(names) {
	case 0:
		return HostResolution{}, NewNotAuthenticatedError()
	case 1:
		return HostResolution{Hostname: names[0], Source: HostSourceUnique}, nil
	default:
		cli := config.Active().CLI
		return HostResolution{}, NewError(
			CodeGeneral,
			ExitGeneral,
			fmt.Sprintf("multiple hosts configured (%s)", strings.Join(names, ", ")),
			fmt.Sprintf("select one with `%s auth use <host>`, or pass --hostname or $%s", cli.Name, cli.HostEnv),
			nil,
		)
	}
}

type hostReporter struct {
	noticed map[string]bool
}

func (r *hostReporter) noticeImplicitHost(w io.Writer, res HostResolution) {
	if w == nil || !res.Ambiguous || res.Hostname == "" {
		return
	}
	if r.noticed == nil {
		r.noticed = map[string]bool{}
	}
	if r.noticed[res.Hostname] {
		return
	}
	r.noticed[res.Hostname] = true
	fmt.Fprintf(w, "current host: %s\n", res.Hostname)
}

func LoadHostOptions(cmd *cobra.Command) (string, ClientOptions, error) {
	res, opts, err := loadHostOptionsForHost(cmd, "", true)
	return res.Hostname, opts, err
}

func loadHostOptionsForHost(cmd *cobra.Command, defaultHostname string, refresh bool) (HostResolution, ClientOptions, error) {
	return hostOptions(cmd, defaultHostname, refresh, hostAuthRequired)
}

func TryLoadHostOptions(cmd *cobra.Command) (string, ClientOptions, error) {
	res, opts, err := tryLoadHostOptionsForHost(cmd, "", true)
	return res.Hostname, opts, err
}

func tryLoadHostOptionsForHost(cmd *cobra.Command, defaultHostname string, refresh bool) (HostResolution, ClientOptions, error) {
	return hostOptions(cmd, defaultHostname, refresh, hostAuthOptional)
}

type hostAuthPolicy int

const (
	hostAuthRequired hostAuthPolicy = iota
	hostAuthOptional
	hostAuthAnonymous
)

func hostOptions(cmd *cobra.Command, defaultHostname string, refresh bool, policy hostAuthPolicy) (HostResolution, ClientOptions, error) {
	optional := policy != hostAuthRequired
	cmd.SetContext(WithAccessSession(cmd.Context()))
	hosts, err := config.LoadHosts()
	if err != nil {
		return HostResolution{}, ClientOptions{}, err
	}
	res, err := resolveHostFrom(cmd, hosts, defaultHostname)
	if optional && errors.Is(err, ErrNotAuthenticated) {
		return HostResolution{}, ClientOptions{}, NewUsageFault(cmd, "No hostname configured.", "Pass --hostname <host>.")
	}
	if err != nil {
		return HostResolution{}, ClientOptions{}, err
	}
	entry, hasMeta := hosts.Metadata(res.Hostname)
	stored := false
	if policy != hostAuthAnonymous && hasMeta {
		if loaded, ok := hosts.Get(res.Hostname); ok {
			entry = loaded
			stored = true
		}
	}
	if !stored && !optional {
		return res, ClientOptions{}, missingHostCredentialsError(res.Hostname, hosts.Names())
	}
	insecure, _ := cmd.Root().PersistentFlags().GetBool("insecure")
	opts, err := HostClientOptions(cmd.Context(), res.Hostname, entry, insecure)
	if err != nil {
		return res, ClientOptions{}, err
	}
	opts.AccessLoginAvailable = func() bool { return CloudflareAccessLoginAvailable(cmd.Root()) }
	if !stored || policy == hostAuthAnonymous {
		return res, opts, nil
	}
	if refresh {
		refreshed, err := refreshHostAuthIfNeeded(cmd.Context(), res.Hostname, entry, opts)
		if err == nil {
			entry = refreshed
		} else {
			var op *OperationalError
			if !optional || errors.As(err, &op) && op.Stage == StageRemoteSucceeded {
				return res, ClientOptions{}, err
			}
		}
	}
	opts.Auth, err = NewAuthFromHost(entry)
	if err != nil {
		if optional {
			opts.Auth = nil
			return res, opts, nil
		}
		return res, ClientOptions{}, err
	}
	if refresh && canRefreshHostAuth(entry) {
		opts.RefreshAuth = refreshAuthFunc(res.Hostname, opts, entry.OAuthToken)
	}
	return res, opts, nil
}

func operationHostOptions(cmd *cobra.Command, spec CommandSpec, dryRun bool) (HostResolution, ClientOptions, error) {
	policy := hostAuthRequired
	if anonymousOnly(spec.Security) {
		policy = hostAuthAnonymous
	} else if dryRun || (spec.Security != nil && spec.Security.Public) {
		policy = hostAuthOptional
	}
	host, opts, err := hostOptions(cmd, spec.DefaultHostname, !dryRun, policy)
	if err == nil {
		opts.Debug, _ = cmd.Root().PersistentFlags().GetBool("debug")
		opts.UserAgent = cmd.Root().Use
	}
	return host, opts, err
}

func notAuthenticatedToHost(string) error {
	return fmt.Errorf("authentication required for selected host: %w", ErrNotAuthenticated)
}

func missingHostCredentialsError(hostname string, configured []string) error {
	cli := config.Active().CLI.Name
	hint := fmt.Sprintf("run `%s auth login --hostname <host>` for that host, or check --hostname", cli)
	if len(configured) > 0 {
		names := make([]string, len(configured))
		for i, name := range configured {
			names[i] = fmt.Sprintf("%q", name)
		}
		hint += "; logged-in hosts: " + strings.Join(names, ", ")
	}
	return NewError(
		CodeNotAuthenticated,
		ExitNotAuthenticated,
		fmt.Sprintf("no credentials for host %q", hostname),
		hint,
		ErrNotAuthenticated,
	)
}

func unsatisfiedSecurityError(hostname string, hint *SecurityHint) error {
	cli := config.Active().CLI.Name
	err := NewError(
		CodeNotAuthenticated,
		ExitNotAuthenticated,
		fmt.Sprintf("credentials for host %q satisfy no auth requirement of this command", hostname),
		fmt.Sprintf("run `%s auth login --hostname <host> --auth-type <type>` with a credential accepted by `commands show <path...> --json` auth.requirements", cli),
		ErrNotAuthenticated,
	)
	err.Detail = sanitizeErrorDetail("accepts: " + securityAcceptance(hint))
	return err
}
