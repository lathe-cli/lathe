package lathe

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/lathe-cli/lathe/pkg/runtime"
	"github.com/spf13/cobra"
)

func customLeaf(name string) runtime.CustomCommand {
	return runtime.CustomCommand{Command: &cobra.Command{Use: name, Short: "Inspect snapshots", Run: func(c *cobra.Command, _ []string) { c.Println("executed") }}, Mutation: runtime.MutationRead}
}

func TestCustomDiscoveryAndExecution(t *testing.T) {
	t.Setenv("MYCTL_CONFIG_DIR", t.TempDir())
	t.Setenv("AI_AGENT", "1")
	t.Setenv("MYCTL_OUTPUT", "")
	call := func(args ...string) string {
		t.Helper()
		leaf := customLeaf("rotate")
		leaf.Parent = []string{"a", "b"}
		leaf.Mutation = runtime.MutationWrite
		leaf.AuthRequired = true
		leaf.Command.Flags().StringP("name", "n", "", "Target")
		dry := leaf.Command.Flags().Bool("dry-run", false, "Preview")
		leaf.Command.Run = nil
		leaf.Command.RunE = func(c *cobra.Command, _ []string) error {
			if !*dry {
				t.Fatal("unexpected execution")
			}
			host, _ := c.Flags().GetString("hostname")
			format, _ := c.Flags().GetString("output")
			c.Println("preview", host, format)
			return nil
		}
		override := customLeaf("list")
		override.Override = &runtime.OperationRef{OperationID: "listItems", DropShortcuts: true}
		top := customLeaf("top")
		group := customLeaf("single")
		group.Parent = []string{"a"}
		hidden := customLeaf("secret")
		hidden.Command.Hidden = true
		mount := WithCommands(func(root *cobra.Command) error {
			return runtime.BuildFlat(root, "core", []runtime.CommandSpec{{Group: "a/b", Use: "list", Aliases: []string{"ls"}, OperationID: "listItems", Method: "GET", PathTpl: "/items", Shortcuts: []runtime.CommandShortcut{{Use: "items"}}}})
		}, top, group, leaf, override, hidden)
		var out, stderr bytes.Buffer
		if code := run(RunOptions{Manifest: []byte("cli:\n  name: myctl\n  short: Test CLI\n"), Mount: mount}, args, &out, &stderr); code != 0 {
			t.Fatalf("%v: %d %s %s", args, code, out.String(), stderr.String())
		}
		return out.String()
	}
	var catalog runtime.Catalog
	if err := json.Unmarshal([]byte(call("commands", "--json")), &catalog); err != nil || len(catalog.Commands) != 4 {
		t.Fatalf("%v %+v", err, catalog)
	}
	if !strings.Contains(call("commands", "--include-hidden", "--json"), "secret") {
		t.Fatal("hidden command missing")
	}
	var entry runtime.CatalogCommand
	if err := json.Unmarshal([]byte(call("commands", "show", "a", "b", "rotate", "--json")), &entry); err != nil || entry.Kind != "custom" || entry.Mutation != "write" || !entry.Auth.Required || entry.DryRun.Mode != "unsupported" || len(entry.Flags) != 2 {
		t.Fatalf("%v %+v", err, entry)
	}
	if !strings.Contains(call("commands", "show", "a", "b", "rotate", "-o", "table"), "--name") {
		t.Fatal("missing flag")
	}
	if !strings.Contains(call("search", "rotate", "--json"), "rotate") {
		t.Fatal("missing search result")
	}
	if !strings.Contains(call("commands", "schema", "--json"), "custom") {
		t.Fatal("missing schema kind")
	}
	if got := call("a", "b", "ls"); got != "executed\n" {
		t.Fatal(got)
	}
	call("snip", "set", "preview", "a b rotate --dry-run")
	if got := call("snip", "preview", "--hostname", "example.invalid"); got != "preview example.invalid json\n" {
		t.Fatal(got)
	}
	if got := call("a", "b", "rotate", "--dry-run", "--hostname", "example.invalid", "-o", "yaml"); got != "preview example.invalid yaml\n" {
		t.Fatal(got)
	}
	call("__lathe", "verify", "--json")
}

func TestCustomRegistrationBoundaries(t *testing.T) {
	root := NewApp(testManifest())
	for _, service := range []string{"one", "two"} {
		if err := runtime.Build(root, service, []runtime.CommandSpec{{Group: "a/b", Use: "fetch", Aliases: []string{"get"}, OperationID: "fetch", Method: "GET", PathTpl: "/items"}}); err != nil {
			t.Fatal(err)
		}
	}
	reject := func(spec runtime.CustomCommand) {
		t.Helper()
		if err := runtime.RegisterCustom(root, spec); err == nil {
			t.Fatalf("accepted %q under %q", spec.Command.Use, spec.Parent)
		}
	}
	for _, name := range []string{"one", "auth", "login", "commands", "search", "snip", "update", "skill", "__lathe", "help", "completion"} {
		reject(customLeaf(name))
	}
	for _, name := range []string{"fetch", "get"} {
		leaf := customLeaf(name)
		leaf.Parent = []string{"one", "a", "b"}
		reject(leaf)
	}
	for _, name := range []string{"hostname", "output", "debug", "insecure", "help", "json"} {
		leaf := customLeaf("local")
		leaf.Command.Flags().Bool(name, false, "")
		reject(leaf)
	}
	leaf := customLeaf("local")
	leaf.Command.Flags().BoolP("other", "o", false, "")
	reject(leaf)
	leaf = customLeaf("local")
	leaf.Mutation = ""
	reject(leaf)
	leaf = customLeaf("fetch")
	leaf.Override = &runtime.OperationRef{OperationID: "missing"}
	reject(leaf)
	leaf.Override.OperationID = "fetch"
	reject(leaf)
	leaf.Override.Service = "one"
	if err := runtime.RegisterCustom(root, leaf); err != nil {
		t.Fatal(err)
	}
	leaf = customLeaf("inspect")
	leaf.Parent = []string{"one", "new"}
	leaf.Arguments = []string{"name"}
	if err := runtime.RegisterCustom(root, leaf); err != nil {
		t.Fatal(err)
	}
	if err := runtime.ValidateCustomCommands(root); err != nil {
		t.Fatal(err)
	}
	leaf.Command.Flags().String("late", "", "")
	if err := runtime.ValidateCustomCommands(root); err == nil {
		t.Fatal("undocumented flag passed verification")
	}
}

func TestCustomVerifyRejectsDrift(t *testing.T) {
	for _, fault := range []string{"mutation", "dry_run", "flag", "missing"} {
		t.Run(fault, func(t *testing.T) {
			t.Setenv("MYCTL_CONFIG_DIR", t.TempDir())
			leaf := customLeaf("inspect")
			leaf.Command.Flags().Bool("dry-run", false, "Preview")
			mount := func(root *cobra.Command) error {
				if err := runtime.RegisterCustom(root, leaf); err != nil {
					return err
				}
				c := leaf.Command
				switch fault {
				case "missing":
					delete(c.Annotations, "lathe.catalog.command")
				case "flag":
					c.Flags().String("late", "", "")
				default:
					var entry runtime.CatalogCommand
					if err := json.Unmarshal([]byte(c.Annotations["lathe.catalog.command"]), &entry); err != nil {
						t.Fatal(err)
					}
					if fault == "mutation" {
						entry.Mutation = runtime.MutationWrite
					} else {
						entry.DryRun = &runtime.CatalogDryRun{Mode: runtime.DryRunHTTPPreview, Flag: "dry-run"}
					}
					raw, err := json.Marshal(entry)
					if err != nil {
						t.Fatal(err)
					}
					c.Annotations["lathe.catalog.command"] = string(raw)
				}
				return nil
			}
			var out, stderr bytes.Buffer
			code := run(RunOptions{Manifest: []byte("cli:\n  name: myctl\n  short: Test CLI\n"), Mount: mount}, []string{"__lathe", "verify", "--json"}, &out, &stderr)
			var report verifyReport
			if code == 0 || json.Unmarshal(out.Bytes(), &report) != nil || report.OK || !strings.Contains(out.String(), "custom_commands") {
				t.Fatalf("%d %s %s", code, out.String(), stderr.String())
			}
		})
	}
}
