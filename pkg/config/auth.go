package config

import (
	"fmt"
	"strings"

	"github.com/lathe-cli/lathe/internal/oauthflow"
)

const (
	AuthLoginOAuthDevice = "oauth_device"
	AuthLoginOAuthPKCE   = "oauth_pkce"
	AuthLoginHostname    = "${hostname}"
	AuthLoginProvider    = "${provider}"
	AuthLoginDeviceLabel = "${device_label}"
	AuthLoginDeviceCode  = "${device_code}"
)

type AuthInfo struct {
	DefaultType  string        `yaml:"default_type,omitempty"`
	APIKeyHeader string        `yaml:"api_key_header,omitempty"`
	Validate     *AuthValidate `yaml:"validate,omitempty"`
	Login        *AuthLogin    `yaml:"login,omitempty"`
}

type AuthLogin struct {
	Issuer       string                `yaml:"issuer,omitempty"`
	ClientID     string                `yaml:"client_id,omitempty"`
	ClientIDEnv  string                `yaml:"client_id_env,omitempty"`
	Audience     string                `yaml:"audience,omitempty"`
	Scopes       []string              `yaml:"scopes,omitempty"`
	RedirectURI  string                `yaml:"redirect_uri,omitempty"`
	ACRValues    string                `yaml:"acr_values,omitempty"`
	Type         string                `yaml:"type"`
	StartPath    string                `yaml:"start_path"`
	TokenPath    string                `yaml:"token_path"`
	RefreshPath  string                `yaml:"refresh_path,omitempty"`
	StartRequest map[string]string     `yaml:"start_request,omitempty"`
	PollRequest  map[string]string     `yaml:"poll_request,omitempty"`
	PollResponse AuthLoginPollResponse `yaml:"poll_response,omitempty"`
}

type AuthLoginPollResponse struct {
	Status       string            `yaml:"status,omitempty"`
	Error        string            `yaml:"error,omitempty"`
	AccessToken  string            `yaml:"access_token,omitempty"`
	RefreshToken string            `yaml:"refresh_token,omitempty"`
	ExpiresIn    string            `yaml:"expires_in,omitempty"`
	UserEmail    string            `yaml:"user_email,omitempty"`
	UserName     string            `yaml:"user_name,omitempty"`
	Contexts     map[string]string `yaml:"contexts,omitempty"`
}

type AuthValidate struct {
	Method  string              `yaml:"method"`
	Path    string              `yaml:"path"`
	Display AuthValidateDisplay `yaml:"display"`
	Assert  *AuthValidateAssert `yaml:"assert,omitempty"`
}

type AuthValidateDisplay struct {
	UsernameField string `yaml:"username_field"`
	FallbackField string `yaml:"fallback_field"`
}

type AuthValidateAssert struct {
	Field    string `yaml:"field,omitempty"`
	NonEmpty bool   `yaml:"non_empty,omitempty"`
}

func validateAuthLoginRequest(name string, request map[string]string, allowed map[string]bool) error {
	for field, value := range request {
		if strings.TrimSpace(field) == "" {
			return fmt.Errorf("auth.login.%s field names must not be empty", name)
		}
		if strings.Contains(value, "${") && !allowed[value] {
			return fmt.Errorf("auth.login.%s field %q has unsupported placeholder %q", name, field, value)
		}
	}
	return nil
}

func normalizeAuth(auth *AuthInfo, contexts map[string]ContextInfo) error {
	auth.DefaultType = strings.ToLower(strings.TrimSpace(auth.DefaultType))
	auth.APIKeyHeader = strings.TrimSpace(auth.APIKeyHeader)
	switch auth.DefaultType {
	case "", "bearer", "apikey", "basic", "oauth":
	default:
		return fmt.Errorf("auth.default_type must be one of bearer, apikey, basic, or oauth")
	}
	if auth.Validate != nil && auth.Validate.Assert != nil {
		auth.Validate.Assert.Field = strings.TrimSpace(auth.Validate.Assert.Field)
		if auth.Validate.Assert.Field == "" && !auth.Validate.Assert.NonEmpty {
			return fmt.Errorf("auth.validate.assert requires field or non_empty")
		}
	}
	login := auth.Login
	if login == nil {
		if auth.DefaultType == "oauth" {
			return fmt.Errorf("auth.default_type oauth requires an auth.login block")
		}
		return nil
	}
	login.Type = strings.ToLower(strings.TrimSpace(login.Type))
	login.StartPath = strings.TrimSpace(login.StartPath)
	login.TokenPath = strings.TrimSpace(login.TokenPath)
	login.RefreshPath = strings.TrimSpace(login.RefreshPath)
	if login.Type == AuthLoginOAuthPKCE {
		return normalizePKCE(login)
	}
	if login.Type != AuthLoginOAuthDevice {
		return fmt.Errorf("auth.login.type must be %q or %q", AuthLoginOAuthDevice, AuthLoginOAuthPKCE)
	}
	if login.Issuer != "" || login.ClientID != "" || login.ClientIDEnv != "" || login.Audience != "" || login.Scopes != nil || login.RedirectURI != "" || login.ACRValues != "" {
		return fmt.Errorf("PKCE configuration requires auth.login.type oauth_pkce")
	}
	if login.StartPath == "" || login.TokenPath == "" {
		return fmt.Errorf("auth.login.start_path and auth.login.token_path are required")
	}
	if !strings.HasPrefix(login.StartPath, "/") || !strings.HasPrefix(login.TokenPath, "/") {
		return fmt.Errorf("auth.login.start_path and auth.login.token_path must start with /")
	}
	if login.RefreshPath != "" && !strings.HasPrefix(login.RefreshPath, "/") {
		return fmt.Errorf("auth.login.refresh_path must start with /")
	}
	if err := validateAuthLoginRequest("start_request", login.StartRequest, map[string]bool{
		AuthLoginHostname: true, AuthLoginProvider: true, AuthLoginDeviceLabel: true,
	}); err != nil {
		return err
	}
	if err := validateAuthLoginRequest("poll_request", login.PollRequest, map[string]bool{
		AuthLoginHostname: true, AuthLoginProvider: true, AuthLoginDeviceLabel: true, AuthLoginDeviceCode: true,
	}); err != nil {
		return err
	}
	fields := &login.PollResponse
	fields.Status = strings.TrimSpace(fields.Status)
	fields.Error = strings.TrimSpace(fields.Error)
	fields.AccessToken = strings.TrimSpace(fields.AccessToken)
	fields.RefreshToken = strings.TrimSpace(fields.RefreshToken)
	fields.ExpiresIn = strings.TrimSpace(fields.ExpiresIn)
	fields.UserEmail = strings.TrimSpace(fields.UserEmail)
	fields.UserName = strings.TrimSpace(fields.UserName)
	for name, path := range fields.Contexts {
		if _, ok := contexts[name]; !ok {
			return fmt.Errorf("auth.login.poll_response.contexts references unknown context %q", name)
		}
		path = strings.TrimSpace(path)
		if path == "" {
			return fmt.Errorf("auth.login.poll_response.contexts.%s must not be empty", name)
		}
		fields.Contexts[name] = path
	}
	return nil
}

func normalizePKCE(login *AuthLogin) error {
	r := login.PollResponse
	if login.StartPath != "" || login.TokenPath != "" || login.RefreshPath != "" || login.StartRequest != nil || login.PollRequest != nil || r.Status != "" || r.Error != "" || r.AccessToken != "" || r.RefreshToken != "" || r.ExpiresIn != "" || r.UserEmail != "" || r.UserName != "" || r.Contexts != nil {
		return fmt.Errorf("oauth_pkce does not accept device login paths or request mappings")
	}
	login.Issuer = strings.TrimSpace(login.Issuer)
	login.ClientID = strings.TrimSpace(login.ClientID)
	login.ClientIDEnv = strings.TrimSpace(login.ClientIDEnv)
	if login.Issuer != "" && !oauthflow.ValidIssuer(login.Issuer) {
		return fmt.Errorf("auth.login.issuer requires HTTPS or an HTTP loopback IP URL without query or fragment")
	}
	if login.ClientIDEnv != "" && !envNamePattern.MatchString(login.ClientIDEnv) {
		return fmt.Errorf("auth.login.client_id_env must be an environment variable name")
	}
	if login.Scopes == nil {
		login.Scopes = []string{"openid", "email"}
	}
	for _, scope := range login.Scopes {
		if strings.TrimSpace(scope) != scope || scope == "" || strings.ContainsAny(scope, " \t\r\n") {
			return fmt.Errorf("auth.login.scopes must contain non-empty scope names without whitespace")
		}
	}
	if login.RedirectURI == "" {
		login.RedirectURI = "http://127.0.0.1:0/callback"
	}
	if _, err := oauthflow.CallbackURL(login.RedirectURI); err != nil {
		return fmt.Errorf("auth.login.redirect_uri: %w", err)
	}
	return nil
}
