package lathe

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lathe-cli/lathe/pkg/runtime"
	"github.com/spf13/cobra"
)

func TestNestedGroupAgentWorkflow(t *testing.T) {
	t.Setenv("MYCTL_CONFIG_DIR", t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/roles" {
			t.Errorf("path=%q", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"roles":[{"id":"reader"}]}`))
	}))
	defer server.Close()
	opts := RunOptions{
		Manifest: []byte("cli:\n  name: myctl\n  short: test cli\n"),
		Mount: func(root *cobra.Command) error {
			return runtime.BuildFlat(root, "core", []runtime.CommandSpec{
				{Group: "iam/roles", Use: "list", Short: "List roles", OperationID: "listRoles", Method: "GET", PathTpl: "/roles", Security: &runtime.SecurityHint{Public: true}},
				{Group: "compute/instances/disks", Use: "list", Short: "List disks", OperationID: "listDisks", Method: "GET", PathTpl: "/disks", Security: &runtime.SecurityHint{Public: true}},
			})
		},
	}
	call := func(args ...string) (int, string) {
		t.Helper()
		var out, err bytes.Buffer
		code := run(opts, args, &out, &err)
		if code != 0 {
			return code, err.String() + out.String()
		}
		return code, out.String()
	}
	for _, args := range [][]string{{"commands", "iam", "--json"}, {"commands", "iam", "roles", "--json"}, {"commands", "iam roles", "--json"}} {
		code, out := call(args...)
		var catalog runtime.Catalog
		if code != 0 || json.Unmarshal([]byte(out), &catalog) != nil || len(catalog.Commands) != 1 || strings.Join(catalog.Commands[0].Path, " ") != "iam roles list" {
			t.Fatalf("%v => %d %s", args, code, out)
		}
	}
	for _, args := range [][]string{{"commands", "show", "iam", "roles", "list", "--json"}, {"commands", "show", "iam roles list", "--json"}} {
		code, out := call(args...)
		var entry runtime.CatalogCommand
		if code != 0 || json.Unmarshal([]byte(out), &entry) != nil || entry.Group != "iam/roles" {
			t.Fatalf("%v => %d %s", args, code, out)
		}
	}
	code, out := call("search", "roles", "--json")
	var results []runtime.SearchResult
	if code != 0 || json.Unmarshal([]byte(out), &results) != nil || len(results) != 1 || strings.Join(results[0].Command.Path, " ") != "iam roles list" {
		t.Fatalf("search => %d %s", code, out)
	}
	code, out = call("__lathe", "verify", "--json")
	var report verifyReport
	if code != 0 || json.Unmarshal([]byte(out), &report) != nil || !report.OK {
		t.Fatalf("verify => %d %s", code, out)
	}
	code, out = call("snip", "set", "roles", "iam roles list")
	if code != 0 {
		t.Fatalf("save snip => %d %s", code, out)
	}
	code, _ = call("snip", "set", "group", "iam roles")
	if code == 0 {
		t.Fatal("snip accepted intermediate group")
	}
	code, out = call("snip", "roles", "--hostname", server.URL, "-o", "json")
	if code != 0 || !strings.Contains(out, `"reader"`) {
		t.Fatalf("execute snip => %d %s", code, out)
	}
	code, out = call("iam", "roles", "list", "--hostname", server.URL, "-o", "json")
	if code != 0 || !strings.Contains(out, `"reader"`) {
		t.Fatalf("execute leaf => %d %s", code, out)
	}
}

func TestNestedGroupVerifyHiddenLeaf(t *testing.T) {
	root := NewApp(testManifest())
	hidden := runtime.CommandSpec{Group: "iam/secrets", Use: "list", Hidden: true, Method: "GET", PathTpl: "/secrets"}
	if err := runtime.BuildFlat(root, "core", []runtime.CommandSpec{
		{Group: "iam/roles", Use: "list", Method: "GET", PathTpl: "/roles"}, hidden,
	}); err != nil {
		t.Fatal(err)
	}
	m := testManifest()
	m.CLI.HostEnv = "MYCTL_HOST"
	m.CLI.ConfigDirEnv = "MYCTL_CONFIG_DIR"
	report := verifyGenerated(root, m)
	if !report.OK || !verifyReportHasCheck(report, "commands_show:iam secrets list") {
		t.Fatalf("hidden leaf not verified: %+v", report)
	}
	leaf, _, _ := root.Find([]string{"iam", "secrets", "list"})
	hidden.Params = []runtime.ParamSpec{{Name: "missing", Flag: "missing", In: runtime.InQuery}}
	runtime.AttachCatalogCommand(leaf, "core", hidden)
	report = verifyGenerated(root, m)
	if report.OK {
		t.Fatal("verification accepted a missing hidden command flag")
	}
}
