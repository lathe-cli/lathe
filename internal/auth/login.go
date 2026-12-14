package auth

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"strings"
	"time"

	"github.com/lathe-cli/lathe/internal/oauthflow"
	"github.com/lathe-cli/lathe/pkg/config"
	"github.com/lathe-cli/lathe/pkg/runtime"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

func newLogin(m *config.Manifest) *cobra.Command {
	pkce := m.Auth.Login != nil && m.Auth.Login.Type == config.AuthLoginOAuthPKCE
	pkceOptions := oauthflow.Options{}
	if pkce {
		login := m.Auth.Login
		pkceOptions = oauthflow.Options{Issuer: login.Issuer, ClientID: login.ClientID, Audience: login.Audience, Scopes: login.Scopes, RedirectURI: login.RedirectURI, ACRValues: login.ACRValues}
	}
	var (
		cloudflareAccess bool
		authType         string
		provider         string
		withToken        bool
		deviceAuth       bool
		noBrowser        bool
		skipValidate     bool
	)
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Authenticate with a host",
		Args:  runtime.UsageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SetContext(runtime.WithAccessSession(cmd.Context()))
			input := cmd.InOrStdin()
			cmd.SetContext(runtime.WithBodyInput(cmd.Context(), input))
			reader := bufio.NewReader(input)
			hostname := rootString(cmd, "hostname")
			hostEnvPresent := false
			if hostname == "" && !cmd.Root().PersistentFlags().Changed("hostname") {
				hostname, hostEnvPresent = os.LookupEnv(m.CLI.HostEnv)
			}
			if cmd.Root().PersistentFlags().Changed("hostname") || hostname != "" || hostEnvPresent {
				if _, err := config.ParseHostname(hostname); err != nil {
					return runtime.InvalidHostname(cmd)
				}
			}
			insecure := rootBool(cmd, "insecure")
			if pkce && hostname == "" && !cmd.Root().PersistentFlags().Changed("hostname") && !hostEnvPresent {
				resolved, err := runtime.ResolveHost(cmd)
				if err == nil {
					hostname = resolved
				} else if !errors.Is(err, runtime.ErrNotAuthenticated) {
					return err
				}
			}
			if hostname == "" && !withToken {
				fmt.Fprint(cmd.ErrOrStderr(), "? Hostname: ")
				line, err := readLine(reader)
				if err != nil {
					return err
				}
				hostname = strings.TrimSpace(line)
			}
			if hostname == "" {
				return runtime.InvalidHostname(cmd)
			}
			parsed, err := config.ParseHostname(hostname)
			if err != nil {
				return runtime.InvalidHostname(cmd)
			}
			hostname = parsed
			authType = strings.ToLower(strings.TrimSpace(authType))
			if pkce && authType != "oauth" {
				for _, flag := range []string{"issuer", "client-id", "audience", "callback", "step-up"} {
					if cmd.Flags().Changed(flag) {
						return runtime.NewUsageFault(cmd, "PKCE login flags require --auth-type oauth", "")
					}
				}
			}
			if deviceAuth {
				if pkce {
					return runtime.NewUsageFault(cmd, "--device-auth requires auth.login.type oauth_device", "Use auth login for the configured PKCE flow")
				}
				if cmd.Flags().Changed("auth-type") && authType != "oauth" {
					return runtime.NewUsageFault(cmd, "--device-auth requires --auth-type oauth", "")
				}
				authType = "oauth"
			}

			hosts, err := config.LoadHosts()
			if err != nil {
				return err
			}
			current, _ := hosts.Metadata(hostname)
			chosenAccess := current.CloudflareAccess
			if cmd.Flags().Changed("cloudflare-access") {
				chosenAccess = cloudflareAccess
			}
			if chosenAccess {
				if !runtime.CloudflareAccessLoginAvailable(cmd.Root()) {
					return runtime.NewError(runtime.CodeUsage, runtime.ExitUsage, "Cloudflare Access requires a CLI with API authentication", "Use a CLI with API authentication. Access setup for public-only CLIs is unsupported", nil)
				}
			}
			opts, err := runtime.HostClientOptions(cmd.Context(), hostname, config.HostEntry{CloudflareAccess: chosenAccess, Insecure: insecure}, false)
			if err != nil {
				return err
			}
			opts.Timeout = 10 * time.Second
			opts.AccessLoginAvailable = func() bool { return runtime.CloudflareAccessLoginAvailable(cmd.Root()) }
			entry := config.HostEntry{AuthType: authType, Insecure: insecure, CloudflareAccess: chosenAccess}
			switch authType {
			case "", "bearer":
				token, err := readSecret(cmd.Context(), input, reader, cmd.ErrOrStderr(), "authentication token", withToken)
				if err != nil {
					return err
				}
				if token == "" {
					return runtime.NewUsageFault(cmd, "authentication token must not be empty", "")
				}
				entry.OAuthToken = token
			case "apikey":
				key, err := readSecret(cmd.Context(), input, reader, cmd.ErrOrStderr(), "API key", withToken)
				if err != nil {
					return err
				}
				if key == "" {
					return runtime.NewUsageFault(cmd, "API key must not be empty", "")
				}
				entry.APIKey = key
				entry.APIKeyHeader = m.Auth.APIKeyHeader
				if !withToken {
					header := entry.APIKeyHeader
					if header == "" {
						header = "X-API-Key"
					}
					fmt.Fprintf(cmd.ErrOrStderr(), "? Header name [%s]: ", header)
					line, err := readLine(reader)
					if err != nil {
						return err
					}
					if h := strings.TrimSpace(line); h != "" {
						entry.APIKeyHeader = h
					}
				}
			case "basic":
				if withToken {
					return runtime.NewUsageFault(cmd, "--with-token supports bearer and apikey authentication", "")
				}
				fmt.Fprint(cmd.ErrOrStderr(), "? Username: ")
				uline, err := readLine(reader)
				if err != nil {
					return err
				}
				entry.BasicUser = strings.TrimSpace(uline)
				if entry.BasicUser == "" {
					return runtime.NewUsageFault(cmd, "username must not be empty", "")
				}
				pass, err := readSecret(cmd.Context(), input, reader, cmd.ErrOrStderr(), "Password", false)
				if err != nil {
					return err
				}
				entry.BasicPassword = pass
			case "oauth":
				if pkce && cmd.Flags().Changed("provider") {
					return runtime.NewUsageFault(cmd, "--provider is a device login option", "Configure the PKCE issuer instead")
				}
				if withToken {
					return runtime.NewUsageFault(cmd, "--with-token cannot be used with --auth-type oauth", "")
				}
				var err error
				if pkce {
					if insecure || current.Insecure {
						return runtime.NewUsageFault(cmd, "OAuth PKCE requires TLS certificate verification", "Remove --insecure and any saved insecure host setting")
					}
					entry, err = oauthPKCELogin(cmd, m, hostname, pkceOptions, chosenAccess, noBrowser)
				} else {
					entry, err = oauthDeviceLogin(cmd, m, hostname, provider, opts, chosenAccess, noBrowser)
				}
				if err != nil {
					return err
				}
			default:
				return runtime.NewUsageFault(cmd, "--auth-type accepts: bearer, apikey, basic, oauth", "")
			}

			if !skipValidate {
				auth, err := runtime.NewAuthFromHost(entry)
				if err != nil {
					return err
				}
				result, err := validateWithAuth(cmd.Context(), hostname, auth, m.Auth.Validate, opts)
				if err != nil {
					if !chosenAccess && !insecure && strings.Contains(err.Error(), "tls:") {
						return runtime.NewOperationalError(runtime.StagePreRequest, "credential validation failed because TLS verification failed", "inspect the server certificate and trusted certificate authorities", err)
					}
					return runtime.NewOperationalError(runtime.StagePreRequest, "credential validation failed", "inspect the hostname, credentials, and server availability", err)
				}
				if result.Username != "" {
					entry.User = result.Username
				}
				if entry.User != "" {
					fmt.Fprintf(cmd.ErrOrStderr(), "✓ Authenticated as %s\n", entry.User)
				}
			}

			elected := false
			if err := config.MutateHosts(cmd.Context(), func(hosts *config.Hosts) error {
				current, _ := hosts.Metadata(hostname)
				contexts := maps.Clone(current.Contexts)
				if contexts == nil {
					contexts = map[string]string{}
				}
				for name, value := range entry.Contexts {
					contexts[name] = value
				}
				entry.Contexts = contexts
				entry.Selected = current.Selected
				hosts.SetCredentials(hostname, entry)
				if hosts.Selected() == "" {
					hosts.Select(hostname)
					elected = true
				}
				return nil
			}); err != nil {
				return err
			}
			saved, err := config.LoadHosts()
			if err != nil {
				return err
			}
			if saved.CredentialStorage(hostname) == "keyring" {
				fmt.Fprintln(cmd.ErrOrStderr(), "Credential storage: OS keyring")
			} else {
				fmt.Fprintln(cmd.ErrOrStderr(), "Credential storage: file (0600 hosts.yml)")
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "✓ Logged in to %s\n", hostname)
			if elected {
				fmt.Fprintf(cmd.ErrOrStderr(), "✓ Now using %s\n", hostname)
			}
			return nil
		},
	}
	authTypeUsage := "Authentication type: bearer, apikey, basic, oauth"
	if m.Auth.DefaultType == "" {
		authTypeUsage = "Authentication type: bearer (default), apikey, basic, oauth"
	}
	cmd.Flags().StringVar(&authType, "auth-type", m.Auth.DefaultType, authTypeUsage)
	cmd.Flags().StringVar(&provider, "provider", "", "OAuth provider hint passed to the service")
	cmd.Flags().BoolVar(&withToken, "with-token", false, "Read token/key from stdin")
	cmd.Flags().BoolVar(&deviceAuth, "device-auth", false, "Use OAuth device login")
	cmd.Flags().BoolVar(&noBrowser, "no-browser", false, "Do not open a browser for OAuth login")
	if pkce {
		cmd.Flags().StringVar(&pkceOptions.Issuer, "issuer", pkceOptions.Issuer, "Trusted OIDC issuer URL")
		cmd.Flags().StringVar(&pkceOptions.ClientID, "client-id", pkceOptions.ClientID, "OAuth public client ID")
		cmd.Flags().StringVar(&pkceOptions.Audience, "audience", pkceOptions.Audience, "Audience requested for the API access token")
		cmd.Flags().StringVar(&pkceOptions.RedirectURI, "callback", pkceOptions.RedirectURI, "HTTP loopback callback URL (port 0 selects an available port)")
		cmd.Flags().BoolVar(&pkceOptions.StepUp, "step-up", false, "Request fresh authentication (does not guarantee MFA)")
	}
	cmd.Flags().BoolVar(&cloudflareAccess, "cloudflare-access", false, "Use Cloudflare Access for this host")
	cmd.Flags().BoolVar(&skipValidate, "skip-validate", false, "Do not validate credentials against the server")
	return cmd
}

func readSecret(ctx context.Context, input io.Reader, reader *bufio.Reader, stderr io.Writer, prompt string, fromStdin bool) (string, error) {
	if fromStdin {
		data, err := runtime.ReadBodyContext(ctx, "-")
		return strings.TrimSpace(string(data)), err
	}
	if file, ok := input.(*os.File); ok && term.IsTerminal(int(file.Fd())) {
		fmt.Fprintf(stderr, "? Paste your %s: ", prompt)
		value, err := readPasswordRobust(file, ctx)
		fmt.Fprintln(stderr)
		return value, err
	}
	line, err := readLine(reader)
	return strings.TrimSpace(line), err
}

func readPasswordRobust(input *os.File, contexts ...context.Context) (s string, err error) {
	ctx := context.Background()
	if len(contexts) > 0 {
		ctx = contexts[0]
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	fd := int(input.Fd())
	state, rawErr := term.MakeRaw(fd)
	if rawErr != nil {

		type result struct {
			data []byte
			err  error
		}
		results := make(chan result, 1)
		go func() { data, err := term.ReadPassword(fd); results <- result{data, err} }()
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case res := <-results:
			if err := ctx.Err(); err != nil {
				return "", err
			}
			if strings.ContainsRune(string(res.data), 3) {
				return "", context.Canceled
			}
			return cleanSecret(string(res.data)), res.err
		}
	}
	defer func() {
		if rerr := term.Restore(fd, state); rerr != nil && err == nil {
			err = rerr
		}
	}()

	type byteResult struct {
		value byte
		err   error
	}
	readByte := func() (byte, error) {
		results := make(chan byteResult, 1)
		go func() { var b [1]byte; _, err := input.Read(b[:]); results <- byteResult{b[0], err} }()
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case res := <-results:
			if err := ctx.Err(); err != nil {
				return 0, err
			}
			return res.value, res.err
		}
	}
	var buf []byte
	for {
		value, err := readByte()
		if err != nil {
			if err == io.EOF {
				break
			}
			return "", err
		}
		switch value {
		case '\r', '\n':
			return cleanSecret(string(buf)), nil
		case 3:
			return "", context.Canceled
		case 4:
			return "", context.Canceled
		case 127, '\b':
			if len(buf) > 0 {
				buf = buf[:len(buf)-1]
			}
		default:
			if value >= 32 {
				buf = append(buf, value)
			}
		}
	}
	return cleanSecret(string(buf)), nil
}

func readLine(r io.Reader) (string, error) {
	br, ok := r.(*bufio.Reader)
	if !ok {
		br = bufio.NewReader(r)
	}
	line, err := br.ReadString('\n')
	if err != nil && err != io.EOF {
		return "", err
	}
	return line, nil
}

func cleanSecret(value string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 32 || r >= 127 && r <= 159 {
			return -1
		}
		return r
	}, value))
}
