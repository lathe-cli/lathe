package runtime

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestResolveShortcut(t *testing.T) {
	var reads, writes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "GET" && r.URL.Path == "/issues" {
			reads.Add(1)
			switch r.URL.Query().Get("q") {
			case "one":
				fmt.Fprint(w, `[{"name":"One","id":"other"},{"name":"one","id":9007199254740993}]`)
			case "invalid":
				fmt.Fprint(w, `[{"name":"invalid","id":"a/b"}]`)
			case "many":
				fmt.Fprint(w, `[{"name":"many","id":1},{"name":"many","id":2}]`)
			default:
				fmt.Fprint(w, "[]")
			}
			return
		}
		writes.Add(1)
		var body map[string]string
		if r.Method != "PATCH" || r.URL.Path != "/issues/9007199254740993" || json.NewDecoder(r.Body).Decode(&body) != nil || body["state"] != "closed" {
			t.Errorf("unexpected request %s %s %v", r.Method, r.URL.Path, body)
		}
		fmt.Fprint(w, "{}")
	}))
	defer server.Close()
	public := &SecurityHint{Public: true}
	lookup := CommandSpec{OperationID: "list", Security: public, Method: "GET", PathTpl: "/issues", Params: []ParamSpec{{Name: "q", Flag: "q", In: InQuery, GoType: "string"}}}
	target := CommandSpec{Method: "PATCH", PathTpl: "/issues/{id}", Security: public, RequestBody: &RequestBody{Required: true}, Params: []ParamSpec{
		{Name: "id", Flag: "id", In: InPath, Required: true, GoType: "string", Resolve: &ResolutionSpec{Operation: lookup, Lookup: Lookup{OperationID: "list", QueryParam: "q", MatchField: "name", ValueField: "id"}}},
		{Name: "state", Flag: "state", In: InBody, Required: true, GoType: "string"},
	}}
	s, err := shortcutSpec(target, CommandShortcut{Use: "close", Body: json.RawMessage(`{"state":"closed"}`)})
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Params) != 1 || s.RequestBody.Required || !target.RequestBody.Required {
		t.Fatal("incorrect shortcut inputs")
	}
	opts := OperationOptions{Hostname: server.URL, DryRun: true}
	input := OperationInput{Values: map[string]any{"id": "name:one"}}
	result, err := InvokeOperation(t.Context(), s, input, opts)
	preview, _ := json.Marshal(result.DryRun)
	if err != nil || reads.Load() != 0 || writes.Load() != 0 || !strings.Contains(string(preview), "closed") {
		t.Fatalf("offline preview %s %v reads=%d writes=%d", preview, err, reads.Load(), writes.Load())
	}
	opts.DryRun = false
	s.Params[0].Resolve.Operation.Method = "POST"
	if _, err := InvokeOperation(t.Context(), s, input, opts); err == nil || reads.Load() != 0 || writes.Load() != 0 {
		t.Fatal("accepted a mutating lookup")
	}
	s.Params[0].Resolve.Operation.Method = "GET"
	for _, conflict := range []OperationInput{{BodySets: []string{"state=open"}}, {BodyStringSets: []string{"state.x=open"}}, {HasFile: true, FileBody: []byte(`{"state":"open"}`)}} {
		conflict.Values = input.Values
		if _, err := InvokeOperation(t.Context(), s, conflict, opts); err == nil || reads.Load() != 0 || writes.Load() != 0 {
			t.Fatal("accepted a preset conflict")
		}
	}
	for _, name := range []string{"none", "many", "invalid"} {
		input.Values["id"] = "name:" + name
		if _, err := InvokeOperation(t.Context(), s, input, opts); err == nil || writes.Load() != 0 {
			t.Fatalf("unsafe lookup %s: %v", name, err)
		}
	}
	for _, id := range []string{"name:one", "9007199254740993"} {
		input.Values["id"] = id
		if _, err := InvokeOperation(t.Context(), s, input, opts); err != nil {
			t.Fatal(err)
		}
	}
	if reads.Load() != 4 || writes.Load() != 2 {
		t.Fatalf("reads=%d writes=%d", reads.Load(), writes.Load())
	}
}
