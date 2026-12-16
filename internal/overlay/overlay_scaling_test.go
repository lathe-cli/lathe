package overlay

import (
	"strings"
	"testing"

	"github.com/lathe-cli/lathe/internal/testutil"
)

func TestParseModule_ExtensionsAnchorsDefaultsFormatsAndBodyFlags(t *testing.T) {
	input := `
x-common: &read_common
  mutation: read

x-body-flags:
  body: &query_body
    flags: [first, where.name]
    empty_object: true

defaults:
  commands:
    - match_commands: ["get-*"]
      mutation: read
      body:
        empty_object: true

formats:
  gib_int:
    preset: bytes
    precision: 0

commands:
  get-vms:
    <<: *read_common
    body: *query_body
    output:
      default_columns: [name, memory, cpu.hz]
      column_formats:
        memory: gib_int
        cpu.hz: hz
  create-vm:
    body:
      flags: false
`
	mod, err := ParseModule([]byte(input))
	testutil.Require(t, err == nil, "ParseModule: %v", err)
	testutil.Require(t, len(mod.Defaults.Commands) == 1 && mod.Defaults.Commands[0].Mutation == "read", "defaults = %+v", mod.Defaults.Commands)
	testutil.Require(t, mod.Defaults.Commands[0].Body != nil && mod.Defaults.Commands[0].Body.EmptyObject != nil && *mod.Defaults.Commands[0].Body.EmptyObject, "default body = %+v", mod.Defaults.Commands[0].Body)
	testutil.Require(t, mod.Formats["gib_int"].Preset == "bytes" && mod.Formats["gib_int"].Precision != nil && *mod.Formats["gib_int"].Precision == 0, "formats = %+v", mod.Formats)

	getVms := mod.Commands["get-vms"]
	testutil.Check(t, getVms.Mutation == "read", "mutation = %q", getVms.Mutation)
	testutil.Require(t, getVms.Body != nil && getVms.Body.Flags.Set && getVms.Body.Flags.Enabled && len(getVms.Body.Flags.Paths) == 2, "body = %+v", getVms.Body)
	testutil.Check(t, getVms.Body.EmptyObject != nil && *getVms.Body.EmptyObject, "empty_object = %v", getVms.Body.EmptyObject)
	testutil.Check(t, getVms.Output != nil && getVms.Output.ColumnFormats["memory"].Preset == "gib_int" && getVms.Output.ColumnFormats["cpu.hz"].Preset == "hz", "column_formats = %+v", getVms.Output)

	createVm := mod.Commands["create-vm"]
	testutil.Check(t, createVm.Body != nil && createVm.Body.Flags.Set && !createVm.Body.Flags.Enabled, "create-vm body = %+v", createVm.Body)
}

func TestParseModule_RejectsUnknownFieldsInsideAnchorsAndFormats(t *testing.T) {
	badAnchor := `
x-bad: &bad
  unknown_field: 123

commands:
  get-vms:
    <<: *bad
`
	_, err := ParseModule([]byte(badAnchor))
	testutil.Require(t, err != nil && strings.Contains(err.Error(), "unknown_field"), "err = %v", err)

	badFormat := `
formats:
  custom:
    kind: scaled_number
    bogus: true
`
	_, err = ParseModule([]byte(badFormat))
	testutil.Require(t, err != nil && strings.Contains(err.Error(), "bogus"), "err = %v", err)

	bomb := `
x-a: &a ["x","x","x","x","x","x","x","x","x","x"]
x-b: &b [*a,*a,*a,*a,*a,*a,*a,*a,*a,*a]
x-c: &c [*b,*b,*b,*b,*b,*b,*b,*b,*b,*b]
x-d: &d [*c,*c,*c,*c,*c,*c,*c,*c,*c,*c]
x-e: &e [*d,*d,*d,*d,*d,*d,*d,*d,*d,*d]
commands:
  get-vms:
    notes: *e
`
	_, err = ParseModule([]byte(bomb))
	testutil.Require(t, err != nil && strings.Contains(err.Error(), "exceeds maximum"), "expected alias expansion limit error, got %v", err)
}
