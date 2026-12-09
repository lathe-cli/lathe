package lathe

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/lathe-cli/lathe/pkg/skillbundle"
	"gopkg.in/yaml.v3"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"unicode"
	"unicode/utf8"

	"github.com/lathe-cli/lathe/pkg/runtime"
	"github.com/spf13/cobra"
)

func TestAcceptedSchemaUX(t *testing.T) {
	var out, diagnostic bytes.Buffer
	code := run(RunOptions{Manifest: []byte("cli:\n  name: myctl\n"), Mount: func(root *cobra.Command) error {
		return runtime.BuildFlat(root, "demo", []runtime.CommandSpec{{Group: "Usage", Use: "daily", Method: "GET"}})
	}}, []string{"commands", "schema", "usage", "daily", "--json"}, &out, &diagnostic)
	var envelope struct {
		Error runtime.LatheError `json:"error"`
	}
	if code != 2 || out.Len() != 0 || json.Unmarshal(diagnostic.Bytes(), &envelope) != nil {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, out.String(), diagnostic.String())
	}
	if !strings.Contains(envelope.Error.Hint, "myctl commands show usage daily --json") || envelope.Error.Detail == "" {
		t.Fatalf("error=%+v", envelope.Error)
	}
}

func TestTerminalUsageInvariantSweep(t *testing.T) {
	paths := [][]string{{}, {"commands"}, {"commands", "show"}, {"commands", "schema"}, {"search"}, {"auth"}, {"auth", "login"}, {"auth", "status"}, {"auth", "logout"}, {"auth", "context"}, {"auth", "context", "set"}, {"auth", "context", "unset"}, {"snip"}, {"snip", "set"}, {"snip", "run"}, {"skill"}, {"skill", "status"}, {"skill", "install"}, {"update"}, {"__lathe"}, {"__lathe", "verify"}, {"__lathe", "version"}, {"usage"}, {"usage", "daily"}, {"usage", "create"}, {"workflow"}}
	modes := [][]string{{"-o", "table"}, {"-o", "json"}, {"-o", "yaml"}, {"-o", "yml"}, {"--json"}}
	t.Setenv("UX_CONFIG_DIR", t.TempDir())
	random := rand.New(rand.NewPCG(19, 31))
	for _, path := range paths {
		for _, mode := range modes {
			for _, stem := range []string{"sk-live-SECRET-9918273", "ghp_SECRETTOKEN12345"} {
				secret := fmt.Sprintf("%s-%x", stem, random.Uint64())
				faults := [][]string{{"--" + secret}, {"-Z" + secret}, {"--debug=" + secret}}
				if len(path) > 0 && path[len(path)-1] == "daily" {
					faults = append(faults, []string{"--limit=" + secret}, []string{"--limit"})
				}
				if len(path) > 0 && (path[len(path)-1] == "show" || path[len(path)-1] == "search" || path[len(path)-1] == "set" || path[len(path)-1] == "unset") {
					faults = append(faults, []string{})
				}
				if len(path) == 0 || path[len(path)-1] == "schema" || path[len(path)-1] == "show" || path[len(path)-1] == "version" || path[len(path)-1] == "daily" || path[len(path)-1] == "auth" {
					faults = append(faults, []string{secret})
				}
				for _, fault := range faults {
					args := append(append(append([]string{}, path...), fault...), mode...)
					var out, stderr bytes.Buffer
					code := run(RunOptions{Manifest: []byte("cli:\n  name: myctl\n  config_dir_env: UX_CONFIG_DIR\ncontexts:\n  workspace:\n    local_set: true\nupdate:\n  github:\n    owner: example\n    repo: demo\n    asset: demo\n"), Mount: mountUXCommands}, args, &out, &stderr)
					if code != runtime.ExitUsage || out.Len() != 0 {
						t.Fatalf("args=%q exit=%d out=%q err=%q", args, code, out.String(), stderr.String())
					}
					if strings.Contains(out.String()+stderr.String(), stem) {
						t.Fatalf("secret echoed: %q", args)
					}
					var detail string
					if mode[0] == "--json" || mode[1] == "json" {
						var envelope struct {
							Error runtime.LatheError `json:"error"`
						}
						if err := json.Unmarshal(stderr.Bytes(), &envelope); err != nil {
							t.Fatalf("args=%q: invalid JSON: %q", args, stderr.String())
						}
						detail = envelope.Error.Detail
					} else if mode[1] == "yaml" || mode[1] == "yml" {
						var envelope struct {
							Error runtime.LatheError `yaml:"error"`
						}
						if err := yaml.Unmarshal(stderr.Bytes(), &envelope); err != nil {
							t.Fatal(err)
						}
						detail = envelope.Error.Detail
					} else {
						_, rest, ok := strings.Cut(stderr.String(), "Detail: ")
						if ok {
							detail, _, _ = strings.Cut(rest, "\n")
						}
					}
					if detail == "" || utf8.RuneCountInString(detail) > 240 {
						t.Fatalf("args=%q detail=%q", args, detail)
					}
					for _, r := range detail {
						if !unicode.IsGraphic(r) {
							t.Fatalf("unsafe detail: %q", detail)
						}
					}
				}
			}
		}
	}
}

func mountUXCommands(root *cobra.Command) error {
	skillbundle.Mount(root, fstest.MapFS{"demo/SKILL.md": {Data: []byte("---\nname: demo\ndescription: Demo commands\n---\n\nUse demo.\n")}}, "demo")
	if err := runtime.BuildFlat(root, "demo", []runtime.CommandSpec{
		{Group: "Usage", Use: "daily", Method: "GET", Long: "Full usage description.", Params: []runtime.ParamSpec{{Name: "limit", Flag: "limit", In: runtime.InQuery, GoType: "int64"}}},
		{Group: "Usage", Use: "create", Method: "POST", RequestBody: &runtime.RequestBody{MediaType: "application/json"}, Params: []runtime.ParamSpec{{Name: "file", Flag: "file", In: runtime.InQuery, GoType: "string"}}},
	}); err != nil {
		return err
	}
	return runtime.BuildWorkflows(root, []runtime.WorkflowSpec{{Use: "workflow"}})
}

func TestCatalogPrefixAndQuotedPath(t *testing.T) {
	root := NewApp(testManifest())
	if err := mountUXCommands(root); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"commands", "usage", "daily", "--json"}, {"commands", "usage daily", "--json"}, {"commands", "demo", "usage", "daily", "--json"}, {"commands", "usage", "daily", "-o", "json"}} {
		out, err := execute(root, args...)
		if err != nil {
			t.Fatal(err)
		}
		var catalog runtime.Catalog
		if err := json.Unmarshal([]byte(out), &catalog); err != nil {
			t.Fatal(err)
		}
		if len(catalog.Commands) != 1 || strings.Join(catalog.Commands[0].Path, " ") != "usage daily" {
			t.Fatalf("catalog=%s", out)
		}
	}
	out, err := execute(root, "commands", "show", "usage daily", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var entry runtime.CatalogCommand
	if err := json.Unmarshal([]byte(out), &entry); err != nil || len(entry.Path) != 2 {
		t.Fatalf("out=%q err=%v", out, err)
	}
}

func TestGeneratedJSONFlagDoesNotSelectOutputMode(t *testing.T) {
	var out, stderr bytes.Buffer
	code := run(RunOptions{Manifest: []byte("cli:\n  name: demo\n"), Mount: func(root *cobra.Command) error {
		return runtime.BuildFlat(root, "demo", []runtime.CommandSpec{{Group: "Items", Use: "list", Method: "GET", Params: []runtime.ParamSpec{{Name: "json", Flag: "json", GoType: "bool", In: runtime.InQuery}}}})
	}}, []string{"items", "list", "--json=true", "--unknown-secret-command"}, &out, &stderr)
	if code != 2 || out.Len() != 0 || json.Valid(stderr.Bytes()) || !strings.Contains(stderr.String(), "Detail:") || strings.Contains(stderr.String(), "unknown-secret-command") {
		t.Fatalf("exit=%d out=%q stderr=%q", code, out.String(), stderr.String())
	}
}

func TestStringFlagValueDoesNotFlipOutputMode(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query().Get("q")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	manifest := []byte("cli:\n  name: demo\n  config_dir_env: FLAG_VAL_CONFIG_DIR\n")
	mount := func(root *cobra.Command) error {
		return runtime.BuildFlat(root, "demo", []runtime.CommandSpec{
			{
				Group:    "Repository",
				Use:      "repo-search",
				Method:   "GET",
				PathTpl:  "/search",
				Security: &runtime.SecurityHint{Public: true},
				Params:   []runtime.ParamSpec{{Name: "q", Flag: "q", In: runtime.InQuery, GoType: "string"}},
			},
			{
				Group:   "Repository",
				Use:     "private-search",
				Method:  "GET",
				PathTpl: "/private-search",
				Params:  []runtime.ParamSpec{{Name: "q", Flag: "q", In: runtime.InQuery, GoType: "string"}},
			},
		})
	}
	t.Setenv("FLAG_VAL_CONFIG_DIR", t.TempDir())

	for _, value := range []string{"--json", "-ojson"} {
		t.Run("success/"+value, func(t *testing.T) {
			var out, stderr bytes.Buffer
			code := run(RunOptions{Manifest: manifest, Mount: mount}, []string{"repository", "repo-search", "--hostname", srv.URL, "--q", value}, &out, &stderr)
			if code != runtime.ExitOK || stderr.Len() != 0 {
				t.Fatalf("exit=%d out=%q stderr=%q", code, out.String(), stderr.String())
			}
			if gotQuery != value {
				t.Fatalf("query=%q want %q", gotQuery, value)
			}
			if json.Valid(out.Bytes()) || !strings.Contains(out.String(), "OK") {
				t.Fatalf("expected table output, got %q", out.String())
			}
		})
	}

	t.Run("auth failure keeps human format", func(t *testing.T) {
		var out, stderr bytes.Buffer
		code := run(RunOptions{Manifest: manifest, Mount: mount}, []string{"repository", "private-search", "--q", "--json"}, &out, &stderr)
		if code != runtime.ExitNotAuthenticated || out.Len() != 0 || json.Valid(stderr.Bytes()) || !strings.Contains(stderr.String(), "Error:") {
			t.Fatalf("exit=%d out=%q stderr=%q", code, out.String(), stderr.String())
		}
	})

	t.Run("flag parse failure skips string flag value", func(t *testing.T) {
		var out, stderr bytes.Buffer
		code := run(RunOptions{Manifest: manifest, Mount: mount}, []string{"repository", "repo-search", "--q", "--json", "--unknown-flag"}, &out, &stderr)
		if code != runtime.ExitUsage || out.Len() != 0 || json.Valid(stderr.Bytes()) || !strings.Contains(stderr.String(), "Error:") {
			t.Fatalf("exit=%d out=%q stderr=%q", code, out.String(), stderr.String())
		}
	})

	t.Run("flag parse failure honors explicit output json after string flag", func(t *testing.T) {
		var out, stderr bytes.Buffer
		code := run(RunOptions{Manifest: manifest, Mount: mount}, []string{"repository", "repo-search", "--q", "--json", "--unknown-flag", "-o", "json"}, &out, &stderr)
		if code != runtime.ExitUsage || out.Len() != 0 || !json.Valid(stderr.Bytes()) {
			t.Fatalf("exit=%d out=%q stderr=%q", code, out.String(), stderr.String())
		}
	})
}
