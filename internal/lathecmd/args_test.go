package lathecmd

import (
	"bytes"
	"strings"
	"testing"

	"github.com/lathe-cli/lathe/internal/testutil"
)

func TestVersionRejectsExtraArguments(t *testing.T) {
	for _, name := range []string{"version", "--version", "-v"} {
		var out bytes.Buffer
		if err := runWithOutputs([]string{name, "extra"}, &out, &out); err == nil || out.Len() != 0 {
			t.Fatalf("%s: %v, %q", name, err, out.String())
		}
	}
}

func TestRunSpecsync_RejectsUnknownSourceAndExtraArguments(t *testing.T) {
	t.Chdir(t.TempDir())
	writeCodegenFile(t, "api/openapi.yaml", `openapi: "3.0.3"
paths: {}
`)
	writeCodegenFile(t, "specs/sources.yaml", `sources:
  acme:
    local_path: ../api
    backend: openapi3
    openapi3:
      files: [openapi.yaml]
`)

	t.Run("unknown source", func(t *testing.T) {
		var out bytes.Buffer
		err := RunSpecsync([]string{"-sources", "specs/sources.yaml", "-cache", ".cache", "-source", "missing"}, &out)
		testutil.Require(t, err != nil, "expected error for unknown -source")
		testutil.Check(t, strings.Contains(err.Error(), "missing"), "error = %v, want missing source name", err)
	})

	t.Run("extra positional argument", func(t *testing.T) {
		var out bytes.Buffer
		err := RunSpecsync([]string{"-sources", "specs/sources.yaml", "-cache", ".cache", "extra"}, &out)
		testutil.Require(t, err != nil, "expected error for extra positional argument")
		testutil.Check(t, strings.Contains(err.Error(), "positional"), "error = %v, want positional argument diagnostic", err)
	})
}

func TestRunGeneration_RejectsExtraArguments(t *testing.T) {
	t.Chdir(t.TempDir())
	seedCodegenProject(t, true)
	for _, tc := range []struct {
		name string
		run  func([]string, *bytes.Buffer) error
	}{
		{name: "codegen", run: func(args []string, out *bytes.Buffer) error { return RunCodegen(args, out) }},
		{name: "bootstrap", run: func(args []string, out *bytes.Buffer) error { return RunBootstrap(args, out) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			err := tc.run([]string{"-sources", "specs/sources.yaml", "-cache", ".cache", "extra"}, &out)
			testutil.Require(t, err != nil, "expected error for extra positional argument")
			testutil.Check(t, strings.Contains(err.Error(), "positional"), "error = %v, want positional argument diagnostic", err)
		})
	}
}
