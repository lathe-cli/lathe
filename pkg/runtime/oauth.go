package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/lathe-cli/lathe/internal/oauthflow"
	"github.com/lathe-cli/lathe/pkg/config"
)

const oauthRefreshSkew = 60

type oauthTokenResponse struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	ExpiresIn    int64     `json:"expires_in"`
	ExpiresAt    time.Time `json:"-"`
}

func refreshAuthFunc(hostname string, opts ClientOptions, rejectedToken string) func(context.Context) (Authenticator, error) {
	return func(ctx context.Context) (Authenticator, error) {
		hosts, err := config.LoadHosts()
		if err != nil {
			return nil, err
		}
		entry, ok := hosts.Get(hostname)
		if !ok {
			return nil, notAuthenticatedToHost(hostname)
		}
		if entry.OAuthToken != "" && entry.OAuthToken != rejectedToken {
			return NewAuthFromHost(entry)
		}
		entry, err = refreshHostAuth(ctx, hostname, entry, opts)
		if err != nil {
			return nil, err
		}
		return NewAuthFromHost(entry)
	}
}

func canRefreshHostAuth(entry config.HostEntry) bool {
	if entry.LoginType == config.AuthLoginOAuthPKCE {
		return entry.OAuthRefreshToken != ""
	}
	if entry.LoginType != "" && entry.LoginType != config.AuthLoginOAuthDevice {
		return false
	}
	login := config.Active().Auth.Login
	return login != nil && login.RefreshPath != "" && entry.OAuthRefreshToken != ""
}

func refreshHostAuthIfNeeded(ctx context.Context, hostname string, entry config.HostEntry, opts ClientOptions) (config.HostEntry, error) {
	if !canRefreshHostAuth(entry) {
		return entry, nil
	}
	if entry.OAuthExpiresAt == 0 || time.Now().Unix()+oauthRefreshSkew < entry.OAuthExpiresAt {
		return entry, nil
	}
	return refreshHostAuth(ctx, hostname, entry, opts)
}

func refreshHostAuth(ctx context.Context, hostname string, entry config.HostEntry, parentOpts ClientOptions) (config.HostEntry, error) {
	updated := entry
	err := config.WithHostRefreshLock(ctx, hostname, func() error {
		hosts, err := config.LoadHosts()
		if err != nil {
			return err
		}
		current, ok := hosts.Get(hostname)
		if !ok {
			return notAuthenticatedToHost(hostname)
		}
		if current.OAuthToken != "" && current.OAuthToken != entry.OAuthToken {
			updated = current
			return nil
		}
		updated, err = refreshHostAuthLocked(ctx, hostname, current, parentOpts)
		return err
	})
	return updated, err
}

func refreshHostAuthLocked(ctx context.Context, hostname string, entry config.HostEntry, parentOpts ClientOptions) (config.HostEntry, error) {
	login := config.Active().Auth.Login
	if !canRefreshHostAuth(entry) {
		return entry, fmt.Errorf("refresh token unavailable; run `%s auth login --auth-type oauth --hostname %s`", config.Active().CLI.Name, hostname)
	}
	var token oauthTokenResponse
	if entry.LoginType == config.AuthLoginOAuthPKCE {
		if entry.Insecure || parentOpts.Insecure {
			return entry, fmt.Errorf("OAuth PKCE refresh requires TLS certificate verification")
		}
		provider, err := oauthflow.Discover(ctx, entry.OAuthIssuer, entry.OAuthClientID)
		if err != nil {
			return entry, err
		}
		refreshed, err := provider.Refresh(entry.OAuthRefreshToken, oauthflow.Identity{Subject: entry.OAuthSubject, Nonce: entry.OAuthNonce})
		if err != nil {
			return entry, err
		}
		token = oauthTokenResponse{AccessToken: refreshed.AccessToken, RefreshToken: refreshed.RefreshToken, ExpiresAt: refreshed.Expiry}
	} else {
		opts, err := HostClientOptions(ctx, hostname, entry, parentOpts.Insecure)
		if err != nil {
			return entry, err
		}
		opts.Timeout = 10 * time.Second
		opts.Transport = parentOpts.Transport
		opts.AccessLoginAvailable = parentOpts.AccessLoginAvailable
		opts.DisallowRedirects = true
		data, err := DoRaw(ctx, hostname, "POST", login.RefreshPath, map[string]string{"refresh_token": entry.OAuthRefreshToken}, opts)
		if err != nil {
			if current, ok := refreshedByAnotherProcess(hostname, entry); ok {
				return current, nil
			}
			return entry, err
		}
		if err := json.Unmarshal(data, &token); err != nil {
			return entry, fmt.Errorf("decode refresh token response: %w", err)
		}
	}
	if token.AccessToken == "" {
		return entry, fmt.Errorf("refresh token response missing access_token")
	}
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	updated := entry
	save := func() error {
		return config.MutateHosts(persistCtx, func(hosts *config.Hosts) error {
			current, ok := hosts.Get(hostname)
			if !ok {
				return notAuthenticatedToHost(hostname)
			}
			if current.OAuthToken != entry.OAuthToken || current.OAuthRefreshToken != entry.OAuthRefreshToken || current.OAuthIssuer != entry.OAuthIssuer || current.OAuthClientID != entry.OAuthClientID {
				updated = current
				return nil
			}
			current.AuthType = "bearer"
			current.OAuthToken = token.AccessToken
			if token.RefreshToken != "" {
				current.OAuthRefreshToken = token.RefreshToken
			}
			if !token.ExpiresAt.IsZero() {
				current.OAuthExpiresAt = token.ExpiresAt.Unix()
			} else if token.ExpiresIn > 0 {
				current.OAuthExpiresAt = time.Now().Add(time.Duration(token.ExpiresIn) * time.Second).Unix()
			} else {
				current.OAuthExpiresAt = 0
			}
			updated = current
			hosts.Set(hostname, current)
			return nil
		})
	}
	var err error
persist:
	for attempt := 0; attempt < 3; attempt++ {
		err = save()
		if err == nil {
			break
		}
		var pathErr *fs.PathError
		if !errors.As(err, &pathErr) {
			break
		}
		select {
		case <-persistCtx.Done():
			err = persistCtx.Err()
			break persist
		case <-time.After(time.Duration(attempt+1) * 25 * time.Millisecond):
		}
	}
	if err != nil {
		return updated, NewOperationalError(StageRemoteSucceeded, "the OAuth token rotated but the new credentials could not be saved", "", err)
	}
	return updated, err
}

func refreshedByAnotherProcess(hostname string, old config.HostEntry) (config.HostEntry, bool) {
	hosts, err := config.LoadHosts()
	if err != nil {
		return config.HostEntry{}, false
	}
	current, ok := hosts.Get(hostname)
	if !ok || current.AuthType != "bearer" || current.OAuthToken == "" {
		return config.HostEntry{}, false
	}
	if current.OAuthToken == old.OAuthToken && current.OAuthRefreshToken == old.OAuthRefreshToken {
		return config.HostEntry{}, false
	}
	return current, true
}
