package oauthflow

import (
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

var errInvalidCallback = errors.New("callback must be an HTTP loopback IP URL with a port and path")

type Options struct {
	Issuer      string
	ClientID    string
	Audience    string
	Scopes      []string
	RedirectURI string
	ACRValues   string
	StepUp      bool
}

type Identity struct {
	Subject string
	Nonce   string
}

type Result struct {
	Token    *oauth2.Token
	Identity Identity
}

type Provider struct {
	ctx    context.Context
	issuer string
	config oauth2.Config
	verify *oidc.IDTokenVerifier
}

type limitedTransport struct {
	base http.RoundTripper
}

func (t limitedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if !ValidServiceURL(r.URL.String()) {
		return nil, errors.New("OAuth endpoint requires HTTPS or a loopback IP URL")
	}
	resp, err := t.base.RoundTrip(r)
	if err == nil {
		resp.Body = &limitedBody{ReadCloser: resp.Body, remaining: 1 << 20}
	}
	return resp, err
}

type limitedBody struct {
	io.ReadCloser
	remaining int
}

func (b *limitedBody) Read(p []byte) (int, error) {
	if b.remaining == 0 {
		return 0, errors.New("OAuth response exceeds the size limit")
	}
	if len(p) > b.remaining {
		p = p[:b.remaining]
	}
	n, err := b.ReadCloser.Read(p)
	b.remaining -= n
	return n, err
}

func Discover(ctx context.Context, issuer, clientID string) (*Provider, error) {
	if !ValidIssuer(issuer) || strings.TrimSpace(clientID) == "" {
		return nil, errors.New("OAuth login requires a trusted issuer and client ID")
	}
	client := &http.Client{
		Timeout:       10 * time.Second,
		Transport:     limitedTransport{base: http.DefaultTransport},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	ctx = oidc.ClientContext(ctx, client)
	provider, err := oidc.NewProvider(ctx, issuer)
	if err != nil {
		return nil, protocolError(ctx, "OIDC discovery failed; inspect auth.login.issuer, its exact trailing slash, and issuer availability")
	}
	var discovery struct {
		Issuer string `json:"issuer"`
		JWKS   string `json:"jwks_uri"`
	}
	endpoint := provider.Endpoint()
	if provider.Claims(&discovery) != nil || discovery.Issuer != issuer || !ValidServiceURL(endpoint.AuthURL) || !ValidServiceURL(endpoint.TokenURL) || !ValidServiceURL(discovery.JWKS) {
		return nil, errors.New("the trusted issuer returned an invalid OIDC configuration")
	}
	endpoint.AuthStyle = oauth2.AuthStyleInParams
	return &Provider{
		ctx: ctx, issuer: issuer,
		config: oauth2.Config{ClientID: clientID, Endpoint: endpoint},
		verify: provider.Verifier(&oidc.Config{ClientID: clientID, SupportedSigningAlgs: []string{"RS256", "RS384", "RS512", "PS256", "PS384", "PS512", "ES256", "ES384", "ES512", "EdDSA"}}),
	}, nil
}

func (p *Provider) Verify(token *oauth2.Token, expected Identity, initial bool) (Identity, error) {
	if !validToken(token) {
		return Identity{}, errors.New("the issuer did not return a valid bearer access token")
	}
	raw, _ := token.Extra("id_token").(string)
	if !initial && token.Extra("id_token") == nil {
		return expected, nil
	}
	identity, err := p.verify.Verify(p.ctx, raw)
	if err != nil || identity.Issuer != p.issuer || identity.Subject == "" {
		return Identity{}, protocolError(p.ctx, "the issuer returned an invalid ID token")
	}
	var claims struct {
		AuthorizedParty string `json:"azp"`
		IssuedAt        int64  `json:"iat"`
	}
	if identity.Claims(&claims) != nil || claims.IssuedAt <= 0 || claims.IssuedAt > time.Now().Add(time.Minute).Unix() || (len(identity.Audience) > 1 && claims.AuthorizedParty == "") || (claims.AuthorizedParty != "" && claims.AuthorizedParty != p.config.ClientID) {
		return Identity{}, errors.New("the ID token has invalid identity claims")
	}
	if (initial || identity.Nonce != "") && subtle.ConstantTimeCompare([]byte(identity.Nonce), []byte(expected.Nonce)) != 1 || expected.Subject != "" && identity.Subject != expected.Subject {
		return Identity{}, errors.New("the ID token does not match this login")
	}
	if identity.AccessTokenHash != "" && identity.VerifyAccessToken(token.AccessToken) != nil {
		return Identity{}, errors.New("the ID token does not match the access token")
	}
	return Identity{Subject: identity.Subject, Nonce: expected.Nonce}, nil
}

func (p *Provider) Refresh(refreshToken string, identity Identity) (*oauth2.Token, error) {
	token, err := p.config.TokenSource(p.ctx, &oauth2.Token{RefreshToken: refreshToken, Expiry: time.Now().Add(-time.Hour)}).Token()
	if err != nil {
		return nil, protocolError(p.ctx, "OAuth refresh failed; run auth login again")
	}
	if identity.Subject != "" {
		_, err = p.Verify(token, identity, false)
	} else if !validToken(token) {
		err = errors.New("the issuer did not return a valid bearer access token")
	}
	if err != nil {
		return nil, err
	}
	return token, nil
}

func protocolError(ctx context.Context, message string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return errors.New(message)
}

func hasOpenID(scopes []string) bool {
	return slices.Contains(scopes, oidc.ScopeOpenID)
}

func validToken(token *oauth2.Token) bool {
	return token.AccessToken != "" && !strings.ContainsAny(token.AccessToken, "\r\n") && strings.EqualFold(token.TokenType, "Bearer") && (token.Expiry.IsZero() || token.Expiry.After(time.Now()))
}
