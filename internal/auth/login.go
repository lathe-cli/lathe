package auth

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"strings"
	"time"

	"github.com/lathe-cli/lathe/pkg/config"
	"github.com/lathe-cli/lathe/pkg/runtime"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

func newLogin(m *config.Manifest) *cobra.Command {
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
			reader := bufio.NewReader(input)
			hostname := rootString(cmd, "hostname")
			insecure := rootBool(cmd, "insecure")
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
			hostname = config.NormalizeHostname(hostname)
			if hostname == "" {
				return runtime.InvalidHostname(cmd)
			}
			authType = strings.ToLower(strings.TrimSpace(authType))
			if deviceAuth {
				if cmd.Flags().Changed("auth-type") && authType != "oauth" {
					return runtime.NewUsageFault(cmd, "--device-auth requires --auth-type oauth", "")
				}
				authType = "oauth"
			}

			hosts, err := config.LoadHosts()
			if err != nil {
				return err
			}
			current, _ := hosts.Get(hostname)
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
				token, err := readSecret(input, reader, cmd.ErrOrStderr(), "authentication token", withToken)
				if err != nil {
					return err
				}
				if token == "" {
					return runtime.NewUsageFault(cmd, "authentication token must not be empty", "")
				}
				entry.OAuthToken = token
			case "apikey":
				key, err := readSecret(input, reader, cmd.ErrOrStderr(), "API key", withToken)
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
				pass, err := readSecret(input, reader, cmd.ErrOrStderr(), "Password", false)
				if err != nil {
					return err
				}
				entry.BasicPassword = pass
			case "oauth":
				if withToken {
					return runtime.NewUsageFault(cmd, "--with-token cannot be used with --auth-type oauth", "")
				}
				var err error
				entry, err = oauthDeviceLogin(cmd, m, hostname, provider, opts, chosenAccess, noBrowser)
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
				current, _ := hosts.Get(hostname)
				contexts := maps.Clone(current.Contexts)
				if contexts == nil {
					contexts = map[string]string{}
				}
				for name, value := range entry.Contexts {
					contexts[name] = value
				}
				entry.Contexts = contexts
				entry.Selected = current.Selected
				hosts.Set(hostname, entry)
				if hosts.Selected() == "" {
					hosts.Select(hostname)
					elected = true
				}
				return nil
			}); err != nil {
				return err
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
	cmd.Flags().BoolVar(&noBrowser, "no-browser", false, "Do not open a browser for OAuth device login")
	cmd.Flags().BoolVar(&cloudflareAccess, "cloudflare-access", false, "Use Cloudflare Access for this host")
	cmd.Flags().BoolVar(&skipValidate, "skip-validate", false, "Do not validate credentials against the server")
	return cmd
}

func readSecret(input io.Reader, reader *bufio.Reader, stderr io.Writer, prompt string, fromStdin bool) (string, error) {
	if fromStdin {
		data, err := io.ReadAll(reader)
		return strings.TrimSpace(string(data)), err
	}
	if file, ok := input.(*os.File); ok && term.IsTerminal(int(file.Fd())) {
		fmt.Fprintf(stderr, "? Paste your %s: ", prompt)
		value, err := readPasswordRobust(file)
		fmt.Fprintln(stderr)
		return value, err
	}
	line, err := readLine(reader)
	return strings.TrimSpace(line), err
}

func readPasswordRobust(input *os.File) (s string, err error) {
	fd := int(input.Fd())
	state, rawErr := term.MakeRaw(fd)
	if rawErr != nil {

		b, err := term.ReadPassword(fd)
		return strings.TrimSpace(string(b)), err
	}
	defer func() {
		if rerr := term.Restore(fd, state); rerr != nil && err == nil {
			err = rerr
		}
	}()

	var buf []byte
	scratch := make([]byte, 1)
	for {
		_, err := input.Read(scratch)
		if err != nil {
			if err == io.EOF {
				break
			}
			return "", err
		}
		switch scratch[0] {
		case '\r', '\n':
			return strings.TrimSpace(string(buf)), nil
		case 3:
			return "", context.Canceled
		case 4:
			return "", context.Canceled
		case 127, '\b':
			if len(buf) > 0 {
				buf = buf[:len(buf)-1]
			}
		default:
			buf = append(buf, scratch[0])
		}
	}
	return strings.TrimSpace(string(buf)), nil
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
