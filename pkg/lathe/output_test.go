package lathe

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/lathe-cli/lathe/pkg/config"
	"github.com/lathe-cli/lathe/pkg/runtime"
)

func clearOutputEnvironment(t *testing.T) {
	t.Helper()
	for _, name := range agentOutputMarkers {
		t.Setenv(name, "")
	}
	t.Setenv("MYCTL_OUTPUT", "")
	t.Setenv("MYCTL_CONFIG_DIR", t.TempDir())
}

func TestAgentOutputDefaults(t *testing.T) {
	for _, marker := range agentOutputMarkers {
		for _, value := range []string{"", "1", "agent-session", "0", "false", " FALSE "} {
			t.Run(marker+"/"+value, func(t *testing.T) {
				clearOutputEnvironment(t)
				t.Setenv(marker, value)
				var out, stderr bytes.Buffer
				code := run(RunOptions{Manifest: []byte("cli:\n  name: myctl\n")}, []string{"commands", "schema"}, &out, &stderr)
				wantJSON := value == "1" || value == "agent-session"
				if code != 0 || stderr.Len() != 0 || json.Valid(out.Bytes()) != wantJSON {
					t.Fatalf("exit=%d stdout=%q stderr=%q", code, out.String(), stderr.String())
				}
			})
		}
	}
}

func TestOutputDefaultPrecedence(t *testing.T) {
	for _, tc := range []struct{ name, setting, env, marker, flag, want string }{
		{name: "human", want: "table"},
		{name: "agent", marker: "1", want: "json"},
		{name: "configured json", setting: "json", want: "json"},
		{name: "configured table", setting: "table", marker: "1", want: "table"},
		{name: "environment", setting: "json", env: " YAML ", marker: "1", want: "yaml"},
		{name: "environment table", env: "table", marker: "1", want: "table"},
		{name: "blank environment", env: " ", marker: "1", want: "json"},
		{name: "explicit table", env: "json", marker: "1", flag: "table", want: "table"},
		{name: "explicit raw", env: "json", marker: "1", flag: "raw", want: "raw"},
		{name: "explicit empty", marker: "1", flag: "empty", want: "table"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearOutputEnvironment(t)
			t.Setenv("AI_AGENT", tc.marker)
			t.Setenv("MYCTL_OUTPUT", tc.env)
			m, err := config.Load([]byte("cli:\n  name: myctl\n  default_output: '" + tc.setting + "'\n"))
			if err != nil {
				t.Fatal(err)
			}
			root := NewApp(m)
			if tc.flag != "" {
				value := tc.flag
				if value == "empty" {
					value = ""
				}
				if err := root.PersistentFlags().Set("output", value); err != nil {
					t.Fatal(err)
				}
			}
			got, err := runtime.OutputMode(root, true)
			if err != nil || got != tc.want {
				t.Fatalf("format=%q error=%v want=%q", got, err, tc.want)
			}
			catalog := runtime.BuildCatalog(root, runtime.CatalogOptions{})
			format, _ := defaultOutputFormat(m)
			if catalog.Output.DefaultFormat != format {
				t.Fatalf("catalog default=%q want=%q", catalog.Output.DefaultFormat, format)
			}
		})
	}
}

func TestInvalidOutputEnvironment(t *testing.T) {
	for _, args := range [][]string{
		{"commands", "schema"}, {"commands", "schema", "--unknown"},
		{"commands", "schema", "--json"}, {"commands", "schema", "-o", "table"}, {"--help"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			clearOutputEnvironment(t)
			t.Setenv("AI_AGENT", "1")
			t.Setenv("MYCTL_OUTPUT", "synthetic-private-value")
			var out, stderr bytes.Buffer
			code := run(RunOptions{Manifest: []byte("cli:\n  name: myctl\n")}, args, &out, &stderr)
			override := args[len(args)-1] == "--json" || args[len(args)-1] == "table" || args[0] == "--help"
			if override && code != 0 || !override && (code != runtime.ExitUsage || !json.Valid(stderr.Bytes())) {
				t.Fatalf("exit=%d out=%q err=%q", code, out.String(), stderr.String())
			}
			if strings.Contains(out.String()+stderr.String(), "synthetic-private-value") {
				t.Fatal("environment value leaked")
			}
		})
	}
}
