package lathe

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/lathe-cli/lathe/pkg/runtime"
	"github.com/spf13/cobra"
)

func TestEmptyHTTPOutput(t *testing.T) {
	clearOutputEnvironment(t)
	var hits atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	opts := RunOptions{Manifest: []byte("cli:\n  name: myctl\n"), Mount: func(root *cobra.Command) error {
		return runtime.BuildFlat(root, "demo", []runtime.CommandSpec{
			{Group: "Items", Use: "collect-optional", Method: "POST", PathTpl: "/collect", Security: &runtime.SecurityHint{Public: true}, Output: runtime.OutputHints{Streaming: &runtime.StreamingHint{Strategy: "ndjson", Policy: &runtime.StreamPolicy{DataFormat: "json", Collect: &runtime.StreamCollectHint{}}}}},
			{Group: "Items", Use: "empty", Method: "DELETE", PathTpl: "/empty", Security: &runtime.SecurityHint{Public: true}},
			{Group: "Items", Use: "collect", Method: "POST", PathTpl: "/collect", Security: &runtime.SecurityHint{Public: true}, Output: runtime.OutputHints{Streaming: &runtime.StreamingHint{Strategy: "ndjson", Policy: &runtime.StreamPolicy{DataFormat: "json", Collect: &runtime.StreamCollectHint{RequireStop: true, StopEvents: []string{"done"}}}}}},
		})
	}}
	for _, operation := range []string{"empty", "collect", "collect-optional"} {
		for _, mode := range []string{"table", "json", "yaml", "raw", "agent"} {
			t.Run(operation+"/"+mode, func(t *testing.T) {
				t.Setenv("AI_AGENT", "")
				args := []string{"--hostname", server.URL, "items", operation}
				if mode == "agent" {
					t.Setenv("AI_AGENT", "1")
				} else {
					args = append(args, "-o", mode)
				}
				before := hits.Load()
				var out, stderr bytes.Buffer
				code := run(opts, args, &out, &stderr)
				if code != 0 || out.Len() != 0 || stderr.Len() != 0 || hits.Load() != before+1 {
					t.Fatalf("exit=%d stdout=%q stderr=%q requests=%d", code, out.String(), stderr.String(), hits.Load()-before)
				}
			})
		}
	}
}

func TestNonemptyJSONOutput(t *testing.T) {
	clearOutputEnvironment(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		bodies := map[string]string{"/null": "null", "/object": "{}", "/array": "[]", "/collect": "{\"kind\":\"done\"}\n"}
		_, _ = io.WriteString(w, bodies[r.URL.Path])
	}))
	defer server.Close()
	opts := RunOptions{Manifest: []byte("cli:\n  name: myctl\n"), Mount: func(root *cobra.Command) error {
		specs := []runtime.CommandSpec{}
		for _, name := range []string{"null", "object", "array", "collect"} {
			spec := runtime.CommandSpec{Group: "Items", Use: name, Method: "GET", PathTpl: "/" + name, Security: &runtime.SecurityHint{Public: true}}
			if name == "collect" {
				spec.Output.Streaming = &runtime.StreamingHint{Strategy: "ndjson", Policy: &runtime.StreamPolicy{DataFormat: "json", EventNamePath: "kind", Collect: &runtime.StreamCollectHint{RequireStop: true, StopEvents: []string{"done"}}}}
			}
			specs = append(specs, spec)
		}
		return runtime.BuildFlat(root, "demo", specs)
	}}
	for _, name := range []string{"null", "object", "array", "collect"} {
		for _, mode := range []string{"json", "yaml", "raw"} {
			t.Run(name+"/"+mode, func(t *testing.T) {
				var out, stderr bytes.Buffer
				code := run(opts, []string{"--hostname", server.URL, "items", name, "-o", mode}, &out, &stderr)
				want := map[string]string{"null": "null", "object": "{}", "array": "[]", "collect": "{}"}[name]
				if name == "collect" && mode == "raw" {
					want = "{\"kind\":\"done\"}"
				}
				if code != 0 || strings.TrimSpace(out.String()) != want || stderr.Len() != 0 {
					t.Fatalf("exit=%d stdout=%q stderr=%q", code, out.String(), stderr.String())
				}
			})
		}
	}
}

func TestWorkflowEmptyStepOutput(t *testing.T) {
	clearOutputEnvironment(t)
	t.Setenv("AI_AGENT", "1")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	defer server.Close()
	for _, from := range []string{"", "${steps.empty}"} {
		opts := RunOptions{Manifest: []byte("cli:\n  name: myctl\n"), Mount: func(root *cobra.Command) error {
			return runtime.BuildWorkflows(root, []runtime.WorkflowSpec{{Use: "flow", OutputFrom: from, Steps: []runtime.WorkflowStepSpec{{ID: "empty", Operation: runtime.CommandSpec{Method: "DELETE", PathTpl: "/empty", Security: &runtime.SecurityHint{Public: true}}}}}})
		}}
		var out, stderr bytes.Buffer
		code := run(opts, []string{"--hostname", server.URL, "flow"}, &out, &stderr)
		if code != 0 || !json.Valid(out.Bytes()) || stderr.Len() != 0 {
			t.Fatalf("exit=%d out=%q stderr=%q", code, out.String(), stderr.String())
		}
		if from != "" && out.String() != "null\n" || from == "" && !strings.Contains(out.String(), `"status": "ok"`) {
			t.Fatalf("output_from=%q stdout=%q", from, out.String())
		}
	}
}
