package lathe

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/quick"

	"github.com/lathe-cli/lathe/internal/codegen/normalize"
	"github.com/lathe-cli/lathe/internal/codegen/rawir"
	"github.com/lathe-cli/lathe/pkg/runtime"
	"github.com/spf13/cobra"
)

func TestCatalogExecutorDryRunProperty(t *testing.T) {
	t.Setenv("MYCTL_CONFIG_DIR", t.TempDir())
	t.Setenv("MYCTL_HOST", "")
	file := filepath.Join(t.TempDir(), "body.json")
	if err := os.WriteFile(file, []byte(`{"from_file":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	names := []string{"file", "set", "set-str", "dry-run", "output", "hostname", "all", "max-pages", "wait", "stream", "output-file", "body-file", "lathe-file", "lathe-file-2", "lathe-set", "lathe-dry-run"}
	locations := []string{runtime.InQuery, runtime.InHeader, runtime.InPath, runtime.InBody}
	property := func(seed uint64) bool {
		op := rawir.RawOperation{Group: "Items", OperationID: "Items_Create", Method: "POST", Path: "/items", RequestBody: &rawir.RawRequestBody{Required: true, MediaType: "application/json"}}
		var bodyParams []runtime.ParamSpec
		for i, name := range names {
			location := locations[(int(seed%4)+i)%4]
			if seed%8 == 0 {
				location = runtime.InQuery
			}
			if location == runtime.InBody {
				flag := name
				if name == "output" || name == "hostname" {
					flag = "body-" + name
				}
				bodyParams = append(bodyParams, runtime.ParamSpec{Name: name, Flag: flag, In: location, GoType: "string"})
			} else {
				op.Parameters = append(op.Parameters, rawir.RawParameter{Name: name, In: location, Type: "string"})
				if location == runtime.InPath {
					op.Path += "/{" + name + "}"
				}
			}
		}
		spec := normalize.Normalize(&rawir.RawModule{Name: "demo", Operations: []rawir.RawOperation{op}})[0]
		spec.Params = append(spec.Params, bodyParams...)
		spec.Security = &runtime.SecurityHint{Public: true}
		spec.Output.Pagination = &runtime.PaginationHint{Strategy: "cursor", TokenParam: "cursor", TokenField: "next"}
		spec.Output.Binary = seed%3 == 0
		if !spec.Output.Binary {
			spec.Output.Streaming = &runtime.StreamingHint{Strategy: "sse", Policy: &runtime.StreamPolicy{DataFormat: "json", Collect: &runtime.StreamCollectHint{}, Live: &runtime.StreamLiveHint{From: "text"}}}
		}
		opts := RunOptions{Manifest: []byte("cli:\n  name: myctl\n  host_env: MYCTL_HOST\n  config_dir_env: MYCTL_CONFIG_DIR\n"), Mount: func(root *cobra.Command) error { return runtime.Build(root, "demo", []runtime.CommandSpec{spec}) }}
		execute := func(args []string) ([]byte, bool) {
			var out, errout bytes.Buffer
			code := run(opts, args, &out, &errout)
			if code != 0 {
				t.Logf("seed=%d args=%v exit=%d stdout=%s stderr=%s", seed, args, code, out.String(), errout.String())
				return nil, false
			}
			return out.Bytes(), true
		}
		raw, ok := execute([]string{"commands", "show", "demo", "items", "create", "--json"})
		if !ok {
			return false
		}
		var entry runtime.CatalogCommand
		if err := json.Unmarshal(raw, &entry); err != nil {
			t.Log(err)
			return false
		}
		if entry.Body == nil || entry.Body.Flags == nil || entry.DryRun == nil || entry.Output.Pagination == nil {
			t.Logf("missing controls: %s", raw)
			return false
		}
		flags := entry.Body.Flags
		args := append([]string{}, entry.Path...)
		args = append(args, "--hostname", "https://example.invalid", "-o", "json", "--"+entry.DryRun.Flag, "--"+flags.Set, "from_set=7", "--"+flags.SetStr, "from_string=007", "--"+entry.Output.Pagination.AllFlag, "--"+entry.Output.Pagination.MaxPagesFlag, "2")
		if entry.Output.Binary != nil {
			args = append(args, "--"+entry.Output.Binary.Flag, "unused-dry-run-file")
		}
		if entry.Output.WaitFlag != "" {
			args = append(args, "--"+entry.Output.WaitFlag)
		}
		if entry.Output.Streaming != nil {
			args = append(args, "--"+entry.Output.Streaming.Flag+"=false")
		}
		wantPath := entry.HTTP.PathTemplate
		wantBody := map[string]any{"from_set": float64(7), "from_string": "007"}
		wantQuery := url.Values{}
		wantHeaders := map[string]string{}
		for i, p := range entry.Flags {
			value := fmt.Sprintf("business-%d-%d", seed, i)
			args = append(args, "--"+p.Flag, value)
			switch p.Location {
			case runtime.InQuery:
				wantQuery.Set(p.Name, value)
			case runtime.InPath:
				wantPath = strings.ReplaceAll(wantPath, "{"+p.Name+"}", url.PathEscape(value))
			case runtime.InHeader:
				wantHeaders[http.CanonicalHeaderKey(p.Name)] = value
			case runtime.InBody:
				wantBody[p.Name] = value
			}
		}
		raw, ok = execute(args)
		if !ok {
			return false
		}
		var preview struct {
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
			Body    map[string]any    `json:"body"`
		}
		if err := json.Unmarshal(raw, &preview); err != nil {
			t.Log(err)
			return false
		}
		target, err := url.Parse(preview.URL)
		if err != nil || target.EscapedPath() != wantPath || target.Query().Encode() != wantQuery.Encode() {
			t.Logf("URL mismatch: %s want %s?%s", raw, wantPath, wantQuery.Encode())
			return false
		}
		for name, value := range wantHeaders {
			if preview.Headers[name] != value {
				t.Logf("header %s mismatch: %s", name, raw)
				return false
			}
		}
		if len(preview.Body) != len(wantBody) {
			t.Logf("body length mismatch: %s", raw)
			return false
		}
		for name, value := range wantBody {
			if preview.Body[name] != value {
				t.Logf("body %s mismatch: %s", name, raw)
				return false
			}
		}
		bodyFlags := map[string]bool{"--" + flags.Set: true, "--" + flags.SetStr: true}
		for _, p := range entry.Flags {
			if p.Location == runtime.InBody {
				bodyFlags["--"+p.Flag] = true
			}
		}
		fileArgs := []string{}
		for i := 0; i < len(args); i++ {
			if bodyFlags[args[i]] {
				i++
				continue
			}
			fileArgs = append(fileArgs, args[i])
		}
		fileArgs = append(fileArgs, "--"+flags.File, file)
		preview.Body = nil
		raw, ok = execute(fileArgs)
		if !ok {
			return false
		}
		if err := json.Unmarshal(raw, &preview); err != nil {
			return false
		}
		if len(preview.Body) != 1 || preview.Body["from_file"] != true {
			t.Logf("file body mismatch: %s", raw)
			return false
		}

		return true
	}
	for seed := uint64(0); seed < 8; seed++ {
		if !property(seed) {
			t.Fatalf("seed %d failed", seed)
		}
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 64, Rand: rand.New(rand.NewSource(261))}); err != nil {
		t.Fatal(err)
	}
}
