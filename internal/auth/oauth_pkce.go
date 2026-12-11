package auth

import (
	"fmt"
	"os"
	"strings"

	"github.com/lathe-cli/lathe/internal/oauthflow"
	"github.com/lathe-cli/lathe/pkg/config"
	"github.com/lathe-cli/lathe/pkg/runtime"
	"github.com/spf13/cobra"
)

func oauthPKCELogin(cmd *cobra.Command, m *config.Manifest, hostname string, options oauthflow.Options, access, noBrowser bool) (config.HostEntry, error) {
	if !cmd.Flags().Changed("client-id") && m.Auth.Login.ClientIDEnv != "" {
		if value, present := os.LookupEnv(m.Auth.Login.ClientIDEnv); present {
			options.ClientID = value
		}
	}
	if options.ClientID == "" {
		return config.HostEntry{}, runtime.NewUsageFault(cmd, "OAuth PKCE requires a client ID", "Set auth.login.client_id, its configured environment variable, or --client-id")
	}
	if options.Issuer == "" {
		options.Issuer = hostname
		if !strings.Contains(options.Issuer, "://") {
			options.Issuer = "https://" + options.Issuer
		}
	}
	if options.RedirectURI == "" {
		options.RedirectURI = "http://127.0.0.1:0/callback"
	}
	if options.Scopes == nil {
		options.Scopes = []string{"openid", "email"}
	}
	result, err := oauthflow.Login(cmd.Context(), options, func(rawURL string) error {
		if _, err := fmt.Fprintln(cmd.ErrOrStderr(), "Open this URL to sign in:", rawURL); err != nil {
			return err
		}
		maybeOpenBrowser(rawURL, noBrowser)
		return nil
	})
	if err != nil {
		return config.HostEntry{}, err
	}
	entry := config.HostEntry{
		AuthType: "bearer", LoginType: config.AuthLoginOAuthPKCE, CloudflareAccess: access,
		OAuthToken: result.Token.AccessToken, OAuthRefreshToken: result.Token.RefreshToken,
		OAuthIssuer: options.Issuer, OAuthClientID: options.ClientID,
		OAuthSubject: result.Identity.Subject, OAuthNonce: result.Identity.Nonce, User: result.Identity.Subject,
	}
	if !result.Token.Expiry.IsZero() {
		entry.OAuthExpiresAt = result.Token.Expiry.Unix()
	}
	return entry, nil
}
