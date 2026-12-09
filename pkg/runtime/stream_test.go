package runtime

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/lathe-cli/lathe/internal/testutil"
)

func TestInvokeOperation_CollectsAndProjectsSSE(t *testing.T) {
	firstSent := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: chunk\rdata: {\"kind\":\"ignored\",\"text\":\"hel\",\"mode\":\"chat\"}\r\r")
		w.(http.Flusher).Flush()
		close(firstSent)
		select {
		case <-release:
			_, _ = io.WriteString(w, "data: {\"kind\":\"chunk\",\"text\":\"lo\"}\r\rdata: {\"kind\":\"done\",\"id\":\"msg-1\",\"usage\":9007199254740993}\r\r")
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()

	hint := &StreamingHint{Strategy: "sse", Policy: &StreamPolicy{
		DataFormat: "json", EventNamePath: "kind",
		Collect: &StreamCollectHint{
			RequireStop: true,
			StopEvents:  []string{"done"},
			Fields: []StreamFieldRule{
				{Events: []string{"chunk"}, From: "text", To: "answer", Reduce: "concat"},
				{Events: []string{"chunk"}, From: "mode", To: "mode", Reduce: "first"},
				{Events: []string{"done"}, From: "id", To: "message_id", Reduce: "last"},
				{Events: []string{"done"}, From: "usage", To: "usage", Reduce: "last"},
			},
		},
		Live: &StreamLiveHint{Events: []string{"chunk"}, From: "text"},
	}}
	out := &observedWriter{wrote: make(chan struct{})}
	resultCh := make(chan OperationResult, 1)
	errCh := make(chan error, 1)
	go func() {
		result, err := invokeOperation(context.Background(), CommandSpec{
			Method: "GET", PathTpl: "/events", Output: OutputHints{Streaming: hint},
		}, OperationInput{}, OperationOptions{Hostname: srv.URL, Client: ClientOptions{MaxRetries: -1}}, operationOutput{live: out})
		resultCh <- result
		errCh <- err
	}()
	select {
	case <-firstSent:
	case <-time.After(time.Second):
		close(release)
		t.Fatal("server did not send the first event")
	}
	select {
	case <-out.wrote:
	case <-time.After(200 * time.Millisecond):
		close(release)
		t.Fatalf("live projection did not write before the response closed: %v", <-errCh)
	}
	close(release)
	if err := <-errCh; err != nil {
		t.Fatalf("invokeOperation: %v", err)
	}
	result := <-resultCh
	if result.Outcome != OperationOutcomeCompleted || out.String() != "hello" {
		t.Fatalf("outcome = %q, live = %q", result.Outcome, out.String())
	}
	got, err := decodeNumberPreserving(result.Data)
	testutil.Require(t, err == nil, "decode result: %v", err)
	want := map[string]any{"answer": "hello", "message_id": "msg-1", "mode": "chat", "usage": json.Number("9007199254740993")}
	testutil.Require(t, reflect.DeepEqual(got, want), "result = %#v, want %#v", got, want)
}

func TestReadSSE_AcceptsStandardLineEndings(t *testing.T) {
	for _, tc := range []struct {
		name string
		end  string
	}{
		{name: "crlf", end: "\r\n"},
		{name: "cr", end: "\r"},
		{name: "lf", end: "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var event, data string
			input := "event: chunk" + tc.end + "data: hello" + tc.end + tc.end
			err := readSSE(strings.NewReader(input), func(gotEvent string, gotData []byte) error {
				event, data = gotEvent, string(gotData)
				return nil
			})
			testutil.Require(t, err == nil, "readSSE: %v", err)
			testutil.Require(t, event == "chunk" && data == "hello", "event = %q, data = %q", event, data)
		})
	}
}

func TestCollectStream_RejectsMissingRequiredStop(t *testing.T) {
	hint := &StreamingHint{Strategy: "ndjson", Policy: &StreamPolicy{
		DataFormat: "json", EventNamePath: "kind",
		Collect: &StreamCollectHint{RequireStop: true, StopEvents: []string{"done"}},
	}}
	outcome := OperationOutcomeCompleted
	if _, err := collectStream(strings.NewReader("{\"kind\":\"chunk\"}\n"), hint, nil, &outcome); err == nil {
		t.Fatal("expected missing terminal event error")
	}

	hint.Policy.Collect.RequireStop = false
	hint.Policy.Collect.ErrorEvents = []string{"failed"}
	_, err := collectStream(strings.NewReader("{\"kind\":\"failed\",\"message\":\"run failed\"}\n"), hint, nil, &outcome)
	if classified := ClassifyError(err); classified == nil || classified.ExitCode != ExitAPIError {
		t.Fatalf("error = %v, classified = %#v", err, classified)
	}
}

func TestReadSSE_StreamBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input string
		want  []string
	}{
		{name: "leading BOM data", input: "\ufeffdata: first\n\n", want: []string{"first"}},
		{name: "leading BOM event", input: "\ufeffevent: chunk\ndata: first\n\n", want: []string{"chunk:first"}},
		{name: "only one BOM", input: "\ufeff\ufeffdata: ignored\n\ndata: second\n\n", want: []string{"second"}},
		{name: "later BOM", input: "data: first\n\n\ufeffdata: ignored\n\n", want: []string{"first"}},
		{name: "unterminated data", input: "data: incomplete"},
		{name: "no blank line LF", input: "data: incomplete\n"},
		{name: "no blank line CR", input: "data: incomplete\r"},
		{name: "no blank line CRLF", input: "data: incomplete\r\n"},
		{name: "completed then incomplete", input: "data: first\n\ndata: incomplete\n", want: []string{"first"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			err := readSSE(strings.NewReader(tc.input), func(event string, data []byte) error {
				value := string(data)
				if event != "" {
					value = event + ":" + value
				}
				got = append(got, value)
				return nil
			})
			testutil.Require(t, err == nil && reflect.DeepEqual(got, tc.want), "events = %#v, want %#v; error = %v", got, tc.want, err)
		})
	}
}

func TestReadSSE_RejectsOversizedLines(t *testing.T) {
	for i, input := range []string{
		":" + strings.Repeat("x", 1<<20) + "\n\n",
		"data: " + strings.Repeat("x", 1<<20) + "\n\n",
	} {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			calls := 0
			err := readSSE(strings.NewReader(input), func(string, []byte) error { calls++; return nil })
			if err == nil || calls != 0 {
				t.Fatalf("oversized event: error=%v, dispatched=%d", err, calls)
			}
		})
	}
}

func TestCollectStream_NestedErrorMessage(t *testing.T) {
	hint := &StreamingHint{Strategy: "sse", Policy: &StreamPolicy{
		DataFormat: "json", Collect: &StreamCollectHint{ErrorEvents: []string{"failed"}},
	}}
	outcome := OperationOutcomeCompleted
	_, err := collectStream(strings.NewReader("event: failed\ndata: {\"error\":{\"message\":\"quota exhausted\"}}\n\n"), hint, nil, &outcome)
	if err == nil || !strings.Contains(ClassifyError(err).Detail, "quota exhausted") {
		t.Fatalf("nested API error was lost: %v", err)
	}
	if classified := ClassifyError(err); classified == nil || classified.ExitCode != ExitAPIError {
		t.Fatalf("nested API error classification: %#v", classified)
	}
}
