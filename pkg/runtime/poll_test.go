package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lathe-cli/lathe/internal/testutil"
)

func TestPollUntilDone_ImmediateSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "done"})
	}))
	defer srv.Close()

	data, err := PollUntilDone(context.Background(), srv.URL, "/status", ClientOptions{Timeout: 5 * time.Second}, 10*time.Second)
	testutil.Require(t, err == nil, "PollUntilDone: %v", err)
	var result map[string]string
	testutil.NoError(t, json.Unmarshal(data, &result))
	testutil.Check(t, result["status"] == "done", "got status %q, want done", result["status"])
}

func fastPollBackoff(t *testing.T) {
	t.Helper()
	prevInit, prevMax := pollInitBackoff, pollMaxBackoff
	pollInitBackoff = 5 * time.Millisecond
	pollMaxBackoff = 20 * time.Millisecond
	t.Cleanup(func() {
		pollInitBackoff = prevInit
		pollMaxBackoff = prevMax
	})
}

func TestPollUntilDone_EventualSuccess(t *testing.T) {
	fastPollBackoff(t)
	var call int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&call, 1)
		if n < 3 {
			w.Header().Set("Location", "/status")
			w.WriteHeader(http.StatusAccepted)
			w.Write([]byte(`{"status":"pending"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "done"})
	}))
	defer srv.Close()

	data, err := PollUntilDone(context.Background(), srv.URL, "/status", ClientOptions{Timeout: 5 * time.Second}, 30*time.Second)
	testutil.Require(t, err == nil, "PollUntilDone: %v", err)
	var result map[string]string
	testutil.NoError(t, json.Unmarshal(data, &result))
	testutil.Check(t, result["status"] == "done", "got status %q, want done", result["status"])
	if atomic.LoadInt32(&call) != 3 {
		t.Errorf("made %d requests, want 3", atomic.LoadInt32(&call))
	}
}

func TestPollUntilDone_AcceptsSameHostAbsoluteLocation(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.RequestURI()
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	if _, err := PollUntilDone(context.Background(), srv.URL, srv.URL+"/status?job=1", ClientOptions{Timeout: 5 * time.Second}, 30*time.Second); err != nil {
		t.Fatalf("PollUntilDone: %v", err)
	}
	testutil.Check(t, gotPath == "/status?job=1", "poll path = %q, want /status?job=1", gotPath)
}

func TestPollUntilDone_AcceptsDefaultPortAbsoluteLocation(t *testing.T) {
	var gotHost string
	opts := ClientOptions{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		gotHost = r.URL.Host
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Header: make(http.Header)}, nil
	})}

	if _, err := PollUntilDone(context.Background(), "api.example.com", "https://api.example.com:443/status", opts, 30*time.Second); err != nil {
		t.Fatalf("PollUntilDone: %v", err)
	}
	testutil.Check(t, gotHost == "api.example.com", "host = %q, want api.example.com", gotHost)
}

func TestPollUntilDone_RejectsCrossHostAbsoluteLocation(t *testing.T) {
	fastPollBackoff(t)
	const querySecret = "poll-location-secret"
	const password = "poll-userinfo-secret"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "https://user:"+password+"@example.com/status?sig="+querySecret)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()

	opts := ClientOptions{Timeout: 5 * time.Second}
	_, err := PollUntilDone(context.Background(), srv.URL, "/status", opts, 30*time.Second)
	testutil.Require(t, err != nil && strings.Contains(err.Error(), "cross-host polling location"), "PollUntilDone error = %v, want cross-host polling location", err)
	if got := ClassifyError(err).Code; got != CodeAPIError {
		t.Fatalf("error code = %q, want %q", got, CodeAPIError)
	}
	testutil.Require(t, !strings.Contains(err.Error(), querySecret) && !strings.Contains(err.Error(), password), "PollUntilDone error leaked Location credential: %v", err)
	testutil.Require(t, strings.Contains(err.Error(), "user:xxxxx@example.com"), "PollUntilDone error did not redact userinfo password: %v", err)
}

func TestPollUntilDone_RejectsCrossHostRedirect(t *testing.T) {
	reached := make(chan string, 1)
	attacker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached <- r.Header.Get("X-API-Key")
		w.WriteHeader(http.StatusOK)
	}))
	defer attacker.Close()

	trusted := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, attacker.URL+"/status", http.StatusFound)
	}))
	defer trusted.Close()

	_, err := PollUntilDone(context.Background(), trusted.URL, "/status", ClientOptions{
		Auth:    APIKeyAuth{Key: "secret"},
		Timeout: 5 * time.Second,
	}, 30*time.Second)
	testutil.Check(t, err != nil, "PollUntilDone followed a cross-host redirect")
	select {
	case key := <-reached:
		t.Errorf("cross-host redirect received X-API-Key %q", key)
	default:
	}
}

func TestPollUntilDone_RelativeLocationCannotChangeAuthority(t *testing.T) {
	var gotHost, gotPath, gotAuth string
	opts := ClientOptions{
		Auth: BearerAuth{Token: "secret"},
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			gotHost = r.URL.Host
			gotPath = r.URL.Path
			gotAuth = r.Header.Get("Authorization")
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Header: make(http.Header)}, nil
		}),
	}

	if _, err := PollUntilDone(context.Background(), "trusted.example", "@attacker.example/status", opts, 30*time.Second); err != nil {
		t.Fatalf("PollUntilDone: %v", err)
	}
	testutil.Require(t, gotHost == "trusted.example" && gotPath == "/@attacker.example/status", "poll target = %q%s, want trusted.example/@attacker.example/status", gotHost, gotPath)
	testutil.Require(t, gotAuth == "Bearer secret", "same-origin authorization = %q", gotAuth)
}

type roundTripFunc = testutil.RoundTripFunc

func TestPollUntilDone_Timeout(t *testing.T) {
	fastPollBackoff(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "/status")
		w.WriteHeader(http.StatusAccepted)
		w.Write([]byte(`{"status":"pending"}`))
	}))
	defer srv.Close()

	_, err := PollUntilDone(context.Background(), srv.URL, "/status", ClientOptions{Timeout: 5 * time.Second}, 40*time.Millisecond)
	testutil.Require(t, err != nil, "expected timeout error")
	if got := ClassifyError(err).Code; got != CodeAPIError {
		t.Fatalf("error code = %q, want %q", got, CodeAPIError)
	}
}

func TestPollUntilDone_TimeoutBoundsRequestAndBackoff(t *testing.T) {
	for _, waiting := range []string{"request", "backoff"} {
		t.Run(waiting, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if waiting == "request" {
					<-r.Context().Done()
					return
				}
				w.WriteHeader(http.StatusAccepted)
			}))
			defer srv.Close()

			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			defer cancel()
			_, err := PollUntilDone(ctx, srv.URL, "/status", ClientOptions{Timeout: 5 * time.Second}, 50*time.Millisecond)
			if err == nil || !strings.Contains(err.Error(), "polling timed out after 50ms") || !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("PollUntilDone error = %v, want polling timeout", err)
			}
			if got := ClassifyError(err).Code; got != CodeAPIError {
				t.Fatalf("error code = %q, want %q", got, CodeAPIError)
			}
			if ctx.Err() != nil {
				t.Fatalf("caller deadline expired before polling returned: %v", ctx.Err())
			}
		})
	}
}

func TestPollUntilDone_ContextCancelDuringRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cancel()
		<-r.Context().Done()
	}))
	defer srv.Close()

	_, err := PollUntilDone(ctx, srv.URL, "/status", ClientOptions{Timeout: 5 * time.Second}, time.Minute)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("PollUntilDone error = %v, want context cancellation", err)
	}
}

func TestPollUntilDone_ContextCancelCauseDuringBackoff(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()

	transport := http.DefaultTransport.(*http.Transport).Clone()
	defer transport.CloseIdleConnections()
	opts := ClientOptions{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		resp, err := transport.RoundTrip(req)
		if err == nil {
			resp.Body = pollCancelBody{ReadCloser: resp.Body, cancel: func() { cancel(errors.New("custom cancellation cause")) }}
		}
		return resp, err
	})}
	_, err := PollUntilDone(ctx, srv.URL, "/status", opts, time.Minute)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("PollUntilDone error = %v, want context cancellation", err)
	}
}

type pollCancelBody struct {
	io.ReadCloser
	cancel func()
}

func (b pollCancelBody) Close() error {
	err := b.ReadCloser.Close()
	b.cancel()
	return err
}

func TestPollUntilDone_ContextCancel(t *testing.T) {
	fastPollBackoff(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "/status")
		w.WriteHeader(http.StatusAccepted)
		w.Write([]byte(`{"status":"pending"}`))
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()

	_, err := PollUntilDone(ctx, srv.URL, "/status", ClientOptions{Timeout: 5 * time.Second}, 30*time.Second)
	testutil.Require(t, err != nil, "expected context error")
}

func TestPollUntilDoneBasePath(t *testing.T) {
	for _, location := range []string{"/V1/ops/1?x=1", "ops/1?x=1", "absolute"} {
		t.Run(location, func(t *testing.T) {
			var got string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got = r.URL.RequestURI(); _, _ = w.Write([]byte(`{}`)) }))
			defer srv.Close()
			if location == "absolute" {
				location = srv.URL + "/V1/ops/1?x=1"
			}
			_, err := PollUntilDone(context.Background(), srv.URL+"/V1", location, ClientOptions{}, time.Second)
			if err != nil || got != "/V1/ops/1?x=1" {
				t.Fatalf("path=%q, err=%v", got, err)
			}
		})
	}
}

func TestPollUntilDoneDeadlineClassification(t *testing.T) {
	for _, parent := range []bool{false, true} {
		t.Run(fmt.Sprint(parent), func(t *testing.T) {
			ctx := context.Background()
			budget := 10 * time.Millisecond
			if parent {
				var cancel context.CancelFunc
				ctx, cancel = context.WithDeadline(ctx, time.Now().Add(-time.Second))
				defer cancel()
				budget = time.Second
			}
			opts := ClientOptions{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) { <-r.Context().Done(); return nil, r.Context().Err() })}
			_, err := PollUntilDone(ctx, "example.com", "/ops/1", opts, budget)
			if !errors.Is(err, context.DeadlineExceeded) || ClassifyError(err).Code != CodeAPIError {
				t.Fatalf("error=%v, code=%s", err, ClassifyError(err).Code)
			}
		})
	}
}
