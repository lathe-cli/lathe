package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/lathe-cli/lathe/pkg/config"
	"github.com/spf13/cobra"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestHardeningPaginationInvalidResponses(t *testing.T) {
	for _, payload := range []string{`not json`, `{"items":{}}`, `{"items":[],"next":42}`, `{"items":[],"next":{}}`, `{"items":[],"next":[]}`, `{"items":[1],"next":"same"}`} {
		t.Run(payload, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, payload) }))
			defer srv.Close()
			_, err := PaginateAll(context.Background(), srv.URL, "GET", "/items", nil, ClientOptions{}, PaginationHint{Strategy: "cursor", TokenParam: "after", TokenField: "next"}, "items", 3)
			if err == nil || ClassifyError(err).Code != CodeAPIError {
				t.Fatalf("invalid pagination succeeded: %v", err)
			}
		})
	}
}

func TestHardeningWaitWithoutLocation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(202) }))
	defer srv.Close()
	_, err := InvokeOperation(context.Background(), CommandSpec{Method: "POST", PathTpl: "/jobs/start"}, OperationInput{}, OperationOptions{Hostname: srv.URL, Wait: true})
	if err == nil || ClassifyError(err).Code != CodeAPIError {
		t.Fatalf("202 without Location succeeded: %v", err)
	}
}

func TestHardeningWaitRelativeLocation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			w.Header().Set("Location", "42")
			w.WriteHeader(202)
			return
		}
		if r.URL.Path != "/jobs/42" {
			t.Errorf("poll path = %q", r.URL.Path)
			w.WriteHeader(404)
			return
		}
		_, _ = io.WriteString(w, `{"done":true}`)
	}))
	defer srv.Close()
	_, err := InvokeOperation(context.Background(), CommandSpec{Method: "POST", PathTpl: "/jobs/start"}, OperationInput{}, OperationOptions{Hostname: srv.URL, Wait: true})
	if err != nil {
		t.Fatal(err)
	}
}

func TestHardeningStreamBounds(t *testing.T) {
	if err := readNDJSON(strings.NewReader(strings.Repeat("x", (1<<20)+1)), func(string, []byte) error { return nil }); err == nil {
		t.Error("oversized NDJSON line accepted")
	}
	if err := readSSE(strings.NewReader(strings.Repeat("data: "+strings.Repeat("x", 1000)+"\n", 4200)+"\n"), func(string, []byte) error { return nil }); err == nil {
		t.Error("oversized SSE event accepted")
	}
}

func TestHardeningCredentialEcho(t *testing.T) {
	for _, auth := range []Authenticator{BearerAuth{Token: "secret-bearer"}, APIKeyAuth{Key: "secret-api-key", Header: "Custom-Key"}, BasicAuth{Username: "user", Password: "secret-password"}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(400)
			secret := r.Header.Get("Authorization")
			if secret == "" {
				secret = r.Header.Get("Custom-Key")
			}
			_, _ = fmt.Fprintf(w, `{"message":%q}`, "echo "+secret)
		}))
		_, err := DoRaw(context.Background(), srv.URL, "GET", "/", nil, ClientOptions{Auth: auth})
		srv.Close()
		var out bytes.Buffer
		FormatError(err, "json", &out)
		if strings.Contains(out.String(), "secret-") || strings.Contains(out.String(), "dXNlcjpzZWNyZXQtcGFzc3dvcmQ=") {
			t.Fatalf("credential echo: %s", out.String())
		}
	}
}

func TestHardeningRotatingRefreshConcurrency(t *testing.T) {
	var posts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if posts.Add(1) > 1 {
			w.WriteHeader(401)
			return
		}
		time.Sleep(100 * time.Millisecond)
		_, _ = io.WriteString(w, `{"access_token":"new-access","refresh_token":"new-refresh","expires_in":3600}`)
	}))
	defer server.Close()
	config.Bind(&config.Manifest{CLI: config.CLIInfo{Name: "hardening", ConfigDirEnv: "HARDENING_CONFIG"}, Auth: config.AuthInfo{Login: &config.AuthLogin{RefreshPath: "/refresh"}}})
	t.Setenv("HARDENING_CONFIG", t.TempDir())
	entry := config.HostEntry{AuthType: "bearer", OAuthToken: "old-access", OAuthRefreshToken: "old-refresh"}
	hosts, err := config.LoadHosts()
	if err != nil {
		t.Fatal(err)
	}
	hosts.Set(server.URL, entry)
	if err := hosts.Save(); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			updated, err := refreshHostAuth(t.Context(), server.URL, entry, ClientOptions{})
			if err == nil && (updated.OAuthToken != "new-access" || updated.OAuthRefreshToken != "new-refresh") {
				err = errors.New("refreshed credentials were not reused")
			}
			results <- err
		}()
	}
	close(start)
	for range 2 {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	if posts.Load() != 1 {
		t.Fatalf("rotating token redeemed %d times", posts.Load())
	}
}

func TestHardeningStageHonesty(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); _, _ = io.WriteString(w, `{}`) }))
	defer server.Close()
	config.Bind(&config.Manifest{CLI: config.CLIInfo{Name: "hardening", ConfigDirEnv: "HARDENING_CONFIG"}})
	t.Setenv("HARDENING_CONFIG", t.TempDir())
	_, err := InvokeOperation(t.Context(), CommandSpec{Method: "POST", PathTpl: "/", Params: []ParamSpec{{Name: "id", Flag: "id", In: InQuery, Required: true, GoType: "string"}}}, OperationInput{}, OperationOptions{Hostname: server.URL})
	if err == nil || calls.Load() != 0 {
		t.Fatal("pre-request failure reached the server")
	}
	remote := CommandSpec{Method: "POST", PathTpl: "/", Security: &SecurityHint{Public: true}, SetContext: &ContextSetHint{Name: "missing", Param: "id"}}
	_, err = InvokeOperation(t.Context(), remote, OperationInput{}, OperationOptions{Hostname: server.URL})
	assertRemoteSuccess := func(t *testing.T, err error) {
		t.Helper()
		var out bytes.Buffer
		if FormatError(err, "json", &out) == 0 || !strings.Contains(out.String(), "already succeeded") || !strings.Contains(out.String(), "do not repeat") || strings.Contains(out.String(), "retry") {
			t.Fatalf("unsafe stage report: %s", out.String())
		}
	}
	assertRemoteSuccess(t, err)
	if calls.Load() != 1 {
		t.Fatalf("remote requests = %d", calls.Load())
	}
	sink, err := createBinaryFile(filepath.Join(t.TempDir(), "result"))
	if err != nil {
		t.Fatal(err)
	}
	if err := sink.tmp.Close(); err != nil {
		t.Fatal(err)
	}
	assertRemoteSuccess(t, binaryCommitError(sink.commit()))
	root := newRootWithModuleGroup()
	root.PersistentFlags().String("hostname", server.URL, "")
	root.PersistentFlags().String("output", "json", "")
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	if err := BuildWorkflows(root, []WorkflowSpec{{Use: "run", Steps: []WorkflowStepSpec{{ID: "first", Operation: CommandSpec{Method: "POST", PathTpl: "/", Security: &SecurityHint{Public: true}}}, {ID: "second", Operation: remote}}}}); err != nil {
		t.Fatal(err)
	}
	root.SetArgs([]string{"run"})
	err = root.Execute()
	var out bytes.Buffer
	if FormatError(err, "json", &out) == 0 || !strings.Contains(out.String(), "workflow step second") || !strings.Contains(out.String(), "already succeeded") || strings.Contains(out.String(), "retry") {
		t.Fatalf("unsafe workflow stage: %s", out.String())
	}
}

func TestHardeningHostnameUsage(t *testing.T) {
	config.Bind(&config.Manifest{CLI: config.CLIInfo{Name: "hardening", HostEnv: "HARDENING_HOST"}})
	hosts := &config.Hosts{}
	for _, raw := range []string{"", "user:secret@api.example", "api.example/../secret", "https://api.example///", "api.example?key=secret", "-bad.example"} {
		root := &cobra.Command{Use: "hardening"}
		root.PersistentFlags().String("hostname", "", "")
		_ = root.PersistentFlags().Set("hostname", raw)
		_, err := resolveHostFrom(root, hosts, "")
		var out bytes.Buffer
		if FormatError(err, "json", &out) != ExitUsage || strings.Contains(out.String(), "secret") {
			t.Fatalf("hostname did not fail safely: %s", out.String())
		}
	}
	validRoot := &cobra.Command{Use: "hardening"}
	validRoot.PersistentFlags().String("hostname", "", "")
	_ = validRoot.PersistentFlags().Set("hostname", "http://127.0.0.1:8787/api/v1")
	res, err := resolveHostFrom(validRoot, hosts, "")
	if err != nil || res.Hostname != "http://127.0.0.1:8787/api/v1" {
		t.Fatalf("valid base-path host rejected: %+v, %v", res, err)
	}
	t.Setenv("HARDENING_HOST", "user:secret@api.example")
	root := &cobra.Command{Use: "hardening"}
	root.PersistentFlags().String("hostname", "", "")
	if _, err := resolveHostFrom(root, hosts, ""); err == nil || ClassifyError(err).ExitCode != ExitUsage {
		t.Fatal("invalid host environment accepted")
	}
}

func TestHardeningWorkflowInputCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	root := &cobra.Command{Use: "hardening"}
	root.PersistentFlags().String("output", "json", "")
	root.SetContext(ctx)
	if err := BuildWorkflows(root, []WorkflowSpec{{Use: "run", Params: []ParamSpec{{Name: "token", Flag: "token", GoType: "string"}}}}); err != nil {
		t.Fatal(err)
	}
	root.SetArgs([]string{"run", "--token-stdin"})
	err := root.Execute()
	if ClassifyError(err).ExitCode != ExitCanceled {
		t.Fatalf("canceled stdin: %v", err)
	}
}

func TestHardeningBoundedErrorBody(t *testing.T) {
	var readBytes int
	reader := &countingErrorBody{remaining: 10 * maxServerErrorBodyBytes, read: &readBytes}
	_, err := DoRaw(t.Context(), "api.example", "GET", "/", nil, ClientOptions{MaxRetries: -1, Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 400, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: reader}, nil
	})})
	if err == nil || readBytes > maxServerErrorBodyBytes+1 {
		t.Fatalf("error body read %d bytes: %v", readBytes, err)
	}
}

type countingErrorBody struct {
	remaining int
	read      *int
}

func (r *countingErrorBody) Read(p []byte) (int, error) {
	if r.remaining == 0 {
		return 0, io.EOF
	}
	n := min(len(p), r.remaining)
	for i := range n {
		p[i] = 'x'
	}
	r.remaining -= n
	*r.read += n
	return n, nil
}
func (*countingErrorBody) Close() error { return nil }

func TestHardeningBinaryCommitSyncFailure(t *testing.T) {
	sink, err := createBinaryFile(filepath.Join(t.TempDir(), "result"))
	if err != nil {
		t.Fatal(err)
	}
	if err := sink.tmp.Close(); err != nil {
		t.Fatal(err)
	}
	if err := sink.commit(); err == nil {
		t.Fatal("closed temporary file committed")
	}
	if _, err := os.Stat(sink.path); !os.IsNotExist(err) {
		t.Fatal("failed commit published a file")
	}
}

func TestHardeningBinaryLinkFallback(t *testing.T) {
	for _, exists := range []bool{false, true} {
		t.Run(fmt.Sprint(exists), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "output")
			sink, err := createBinaryFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := sink.tmp.WriteString("new output"); err != nil {
				t.Fatal(err)
			}
			err = sink.commitWithLink(func(string, string) error {
				if exists {
					if err := os.WriteFile(path, []byte("other writer"), 0600); err != nil {
						t.Fatal(err)
					}
				}
				return &os.LinkError{Op: "link", Err: syscall.EOPNOTSUPP}
			})
			if exists && !errors.Is(err, errBinaryOutputExists) || !exists && err != nil {
				t.Fatalf("fallback error: %v", err)
			}
			data, readErr := os.ReadFile(path)
			if readErr != nil {
				t.Fatal(readErr)
			}
			want := "new output"
			if exists {
				want = "other writer"
			}
			if string(data) != want {
				t.Fatalf("fallback overwrote output: %q", data)
			}
		})
	}
}

func TestHardeningBodyCursorPrecision(t *testing.T) {
	raw := []byte(`{"keep":18446744073709551615,"precise":1.234567890123456789e30,"nested":[[9007199254740993]],"after":""}`)
	decoded, err := decodeNumberPreserving(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []any{raw, json.RawMessage(raw), decoded} {
		calls := 0
		opts := ClientOptions{MaxRetries: -1, Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			request, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatal(err)
			}
			for _, number := range []string{"18446744073709551615", "1.234567890123456789e30", "9007199254740993"} {
				if !bytes.Contains(request, []byte(number)) {
					t.Errorf("page %d lost numeric token %s", calls, number)
				}
			}
			payload := `{"items":[18446744073709551615],"next":"next"}`
			if calls == 2 {
				payload = `{"items":[9007199254740993],"next":null}`
				if !bytes.Contains(request, []byte(`"after":"next"`)) {
					t.Error("cursor was not set")
				}
			}
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(payload))}, nil
		})}
		data, err := PaginateAll(t.Context(), "api.example", "POST", "/query", body, opts, PaginationHint{Strategy: "body-cursor", TokenParam: "after", TokenField: "next"}, "items", 3)
		if err != nil || calls != 2 || string(data) != `{"items":[18446744073709551615,9007199254740993]}` {
			t.Fatalf("pagination: calls=%d data=%s err=%v", calls, data, err)
		}
	}
}

func TestHardeningRefreshPersistsAfterCancellation(t *testing.T) {
	config.Bind(&config.Manifest{CLI: config.CLIInfo{Name: "hardening", ConfigDirEnv: "HARDENING_CONFIG"}, Auth: config.AuthInfo{Login: &config.AuthLogin{RefreshPath: "/refresh"}}})
	t.Setenv("HARDENING_CONFIG", t.TempDir())
	entry := config.HostEntry{AuthType: "bearer", OAuthToken: "old", OAuthRefreshToken: "old-refresh"}
	hosts, err := config.LoadHosts()
	if err != nil {
		t.Fatal(err)
	}
	hosts.Set("api.example", entry)
	if err := hosts.Save(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	opts := ClientOptions{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		cancel()
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"access_token":"new","refresh_token":"new-refresh"}`))}, nil
	})}
	if _, err := refreshHostAuth(ctx, "api.example", entry, opts); err != nil {
		t.Fatal(err)
	}
	saved, err := config.LoadHosts()
	if err != nil {
		t.Fatal(err)
	}
	current, _ := saved.Get("api.example")
	if current.OAuthToken != "new" || current.OAuthRefreshToken != "new-refresh" {
		t.Fatal("canceling the request discarded rotated credentials")
	}
}
