package oauthflow

import (
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"golang.org/x/oauth2"
)

func Login(ctx context.Context, options Options, showURL func(string) error) (Result, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	callback, err := CallbackURL(options.RedirectURI)
	if err != nil {
		return Result{}, err
	}
	p, err := Discover(ctx, options.Issuer, options.ClientID)
	if err != nil {
		return Result{}, err
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", callback.Host)
	if err != nil {
		return Result{}, errors.New("the login callback listener cannot start; select an available loopback port")
	}
	defer func() { _ = listener.Close() }()
	callback.Host = listener.Addr().String()
	p.config.RedirectURL, p.config.Scopes = callback.String(), options.Scopes
	state, nonce, verifier := oauth2.GenerateVerifier(), oauth2.GenerateVerifier(), oauth2.GenerateVerifier()
	type response struct {
		code string
		err  error
	}
	completed := make(chan response, 1)
	var once sync.Once
	server := &http.Server{
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second,
		IdleTimeout: 10 * time.Second, MaxHeaderBytes: 16 << 10, ErrorLog: log.New(io.Discard, "", 0),
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("Connection", "close")
			query, err := url.ParseQuery(r.URL.RawQuery)
			if r.Method != http.MethodGet || r.URL.EscapedPath() != callback.EscapedPath() || r.Host != callback.Host || err != nil || len(query["state"]) != 1 || subtle.ConstantTimeCompare([]byte(query.Get("state")), []byte(state)) != 1 {
				http.Error(w, "The login callback is invalid.", http.StatusBadRequest)
				return
			}
			value := response{}
			if len(query["error"]) != 0 {
				value.err = errors.New("authorization did not complete; run auth login again")
			} else if len(query["code"]) != 1 || query.Get("code") == "" {
				http.Error(w, "The login callback is invalid.", http.StatusBadRequest)
				return
			} else {
				value.code = query.Get("code")
			}
			accepted := false
			once.Do(func() { accepted = true })
			if !accepted {
				http.Error(w, "This login callback was already received.", http.StatusConflict)
				return
			}
			_, _ = io.WriteString(w, "Authorization received. Return to the command to see the result.\n")
			completed <- value
		}),
	}
	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		_ = server.Serve(listener)
	}()
	defer func() {
		if ctx.Err() != nil {
			_ = server.Close()
		} else {
			shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancelShutdown()
			if server.Shutdown(shutdownCtx) != nil {
				_ = server.Close()
			}
		}
		<-serveDone
	}()
	parameters := []oauth2.AuthCodeOption{oauth2.S256ChallengeOption(verifier)}
	if hasOpenID(options.Scopes) {
		parameters = append(parameters, oauth2.SetAuthURLParam("nonce", nonce))
	}
	if options.Audience != "" {
		parameters = append(parameters, oauth2.SetAuthURLParam("audience", options.Audience))
	}
	if options.StepUp {
		parameters = append(parameters, oauth2.SetAuthURLParam("prompt", "login"))
	}
	if options.ACRValues != "" {
		parameters = append(parameters, oauth2.SetAuthURLParam("acr_values", options.ACRValues))
	}
	if err := showURL(p.config.AuthCodeURL(state, parameters...)); err != nil {
		return Result{}, err
	}
	var received response
	select {
	case <-ctx.Done():
		return Result{}, ctx.Err()
	case <-serveDone:
		return Result{}, errors.New("the login callback listener stopped")
	case received = <-completed:
	}
	if received.err != nil {
		return Result{}, received.err
	}
	token, err := p.config.Exchange(p.ctx, received.code, oauth2.VerifierOption(verifier))
	if err != nil {
		return Result{}, protocolError(ctx, "the authorization code exchange failed; run auth login again")
	}
	result := Result{Token: token}
	if hasOpenID(options.Scopes) {
		result.Identity, err = p.Verify(token, Identity{Nonce: nonce}, true)
	} else if !validToken(token) {
		err = errors.New("the issuer did not return a valid bearer access token")
	}
	if err != nil {
		return Result{}, err
	}
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	return result, nil
}
