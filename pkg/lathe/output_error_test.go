package lathe

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/lathe-cli/lathe/pkg/runtime"
	"github.com/spf13/cobra"
)

func TestDefaultOutputErrors(t *testing.T) {
	for _, tc := range []struct {
		name, env string
		args      []string
		wantJSON  bool
		wantYAML  bool
	}{
		{name: "unknown command", env: "json", args: []string{"absent"}, wantJSON: true},
		{name: "unknown flag", env: "json", args: []string{"commands", "--unknown"}, wantJSON: true},
		{name: "yaml parse error", env: "yaml", args: []string{"commands", "--unknown"}, wantYAML: true},
		{name: "yaml invalid output", env: "yaml", args: []string{"commands", "-o", "bogus"}, wantYAML: true},
		{name: "json invalid parse output", env: "json", args: []string{"commands", "-o", "bogus", "--unknown"}, wantJSON: true},
		{name: "explicit table", env: "json", args: []string{"commands", "--unknown", "-o", "table"}},
		{name: "explicit raw", env: "json", args: []string{"commands", "--unknown", "-o", "raw"}},
		{name: "explicit empty", env: "json", args: []string{"commands", "--unknown", "--output="}},
		{name: "json conflict table", args: []string{"commands", "--json", "-o", "table"}, wantJSON: true},
		{name: "json conflict yaml", args: []string{"commands", "--json", "-o", "yaml"}, wantJSON: true},
		{name: "json conflict args", args: []string{"search", "--json", "-o", "table"}, wantJSON: true},
		{name: "catalog raw default", env: "raw", args: []string{"commands"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearOutputEnvironment(t)
			t.Setenv("MYCTL_OUTPUT", tc.env)
			var out, stderr bytes.Buffer
			code := run(RunOptions{Manifest: []byte("cli:\n  name: myctl\n")}, tc.args, &out, &stderr)
			if code != runtime.ExitUsage || out.Len() != 0 || json.Valid(stderr.Bytes()) != tc.wantJSON || strings.HasPrefix(stderr.String(), "error:\n") != tc.wantYAML {
				t.Fatalf("exit=%d out=%q stderr=%q", code, out.String(), stderr.String())
			}
		})
	}
}

func TestStartupOutputDefaults(t *testing.T) {
	clearOutputEnvironment(t)
	t.Setenv("AI_AGENT", "1")
	var out, stderr bytes.Buffer
	code := run(RunOptions{Manifest: []byte("cli: {}")}, nil, &out, &stderr)
	if code != runtime.ExitGeneral || !json.Valid(stderr.Bytes()) {
		t.Fatalf("exit=%d stderr=%q", code, stderr.String())
	}
	t.Setenv("MYCTL_OUTPUT", "yaml")
	stderr.Reset()
	code = run(RunOptions{Manifest: []byte("cli:\n  name: myctl\n"), Mount: func(*cobra.Command) error { return errors.New("mount") }}, nil, &out, &stderr)
	if code != runtime.ExitGeneral || !strings.HasPrefix(stderr.String(), "error:\n") {
		t.Fatalf("exit=%d stderr=%q", code, stderr.String())
	}
}

func TestSnipOutputDefaults(t *testing.T) {
	clearOutputEnvironment(t)
	t.Setenv("AI_AGENT", "1")
	opts := RunOptions{Manifest: []byte("cli:\n  name: myctl\n  default_output: yaml\n")}
	for _, tc := range []struct {
		name, command string
		wantJSON      bool
		human         bool
	}{
		{name: "catalog", command: "commands schema --json", wantJSON: true},
		{name: "human-failure", command: "search -o table", human: true},
		{name: "json-failure", command: "search -o json", wantJSON: true},
		{name: "conflict", command: "search --json -o table", wantJSON: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, stderr bytes.Buffer
			code := run(opts, []string{"snip", "set", tc.name, tc.command}, &out, &stderr)
			if code != 0 {
				t.Fatalf("save exit=%d stderr=%q", code, stderr.String())
			}
			out.Reset()
			stderr.Reset()
			code = run(opts, []string{"snip", tc.name}, &out, &stderr)
			if tc.name == "catalog" {
				if code != 0 || !json.Valid(out.Bytes()) {
					t.Fatalf("exit=%d out=%q stderr=%q", code, out.String(), stderr.String())
				}
			} else if code != runtime.ExitUsage || json.Valid(stderr.Bytes()) != tc.wantJSON || tc.human && !strings.HasPrefix(stderr.String(), "Error:") {
				t.Fatalf("exit=%d stderr=%q", code, stderr.String())
			}
		})
	}
	t.Setenv("MYCTL_OUTPUT", "invalid")
	for _, args := range [][]string{{"snip", "--help"}, {"snip", "-o", "json", "catalog"}, {"-o", "json", "snip", "catalog"}} {
		var out, stderr bytes.Buffer
		if code := run(opts, args, &out, &stderr); code != 0 {
			t.Fatalf("args=%v exit=%d stderr=%q", args, code, stderr.String())
		}
	}
}

func TestAuthStatusAgentDefault(t *testing.T) {
	clearOutputEnvironment(t)
	t.Setenv("CLAUDECODE", "1")
	var out, stderr bytes.Buffer
	code := run(RunOptions{Manifest: []byte("cli:\n  name: myctl\n")}, []string{"auth", "status"}, &out, &stderr)
	if code != runtime.ExitNotAuthenticated || out.Len() != 0 || !json.Valid(stderr.Bytes()) {
		t.Fatalf("exit=%d out=%q stderr=%q", code, out.String(), stderr.String())
	}
}
