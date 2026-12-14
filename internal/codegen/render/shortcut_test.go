package render

import (
	"testing"

	"github.com/lathe-cli/lathe/internal/overlay"
	"github.com/lathe-cli/lathe/pkg/runtime"
	"gopkg.in/yaml.v3"
)

func TestShortcutBindings(t *testing.T) {
	public := &runtime.SecurityHint{Public: true}
	source := runtime.CommandSpec{Group: "issues", Use: "list", Method: "GET", OperationID: "list", Security: public}
	target := runtime.CommandSpec{Group: "org/issues", Use: "update", Method: "PATCH", OperationID: "update", Security: public,
		Params:      []runtime.ParamSpec{{In: "path", Name: "id", Flag: "id", GoType: "string"}},
		RequestBody: &runtime.RequestBody{Required: true, Schema: &runtime.SchemaSpec{Type: "object", Required: []string{"state", "title"}, Properties: map[string]*runtime.SchemaSpec{"title": {Type: "string"}, "state": {Type: "string", Enum: []string{"open", "closed"}}}}}}
	compile := func(src, dst runtime.CommandSpec, body string) error {
		var mod overlay.Module
		if err := yaml.Unmarshal([]byte(`commands:
  update:
    params:
      id:
        resolve: {operation_id: list, match_field: name, value_field: id}
    shortcuts:
      - {use: close, body: `+body+`}
      - {use: reopen, scope: group, body: {state: open}}
`), &mod); err != nil {
			return err
		}
		specs, err := MergeOverlayModule([]runtime.CommandSpec{src, dst}, mod)
		if err != nil {
			return err
		}
		return ValidateShortcuts(nil, specs, true)
	}
	const valid = "{state: closed}"
	if err := compile(source, target, valid); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{"{}", "{state: invalid}", "{state: false}", "{typo: closed}", "{state: 2026-12-14}"} {
		if compile(source, target, body) == nil {
			t.Errorf("accepted %s", body)
		}
	}
	sensitive := target
	sensitive.RequestBody = &runtime.RequestBody{}
	if compile(source, sensitive, "{password: null}") == nil {
		t.Fatal("accepted a sensitive preset")
	}
	sensitive.Params = append([]runtime.ParamSpec(nil), target.Params...)
	sensitive.Params[0].Format = "password"
	if compile(source, sensitive, valid) == nil {
		t.Fatal("accepted a sensitive lookup")
	}
	for _, request := range []*runtime.RequestBody{nil, {MediaType: "application/octet-stream"}, {MediaType: "multipart/form-data"}, {Template: "{}"}} {
		dst := target
		dst.RequestBody = request
		if compile(source, dst, valid) == nil {
			t.Errorf("accepted body %v", request)
		}
	}
	for label, change := range map[string]func(*runtime.CommandSpec){
		"missing":    func(s *runtime.CommandSpec) { s.OperationID = "other" },
		"hidden":     func(s *runtime.CommandSpec) { s.Hidden = true },
		"mutation":   func(s *runtime.CommandSpec) { s.Mutation = runtime.MutationWrite },
		"host":       func(s *runtime.CommandSpec) { s.DefaultHostname = "other.example" },
		"auth":       func(s *runtime.CommandSpec) { s.Security = nil },
		"pagination": func(s *runtime.CommandSpec) { s.Output.Pagination = &runtime.PaginationHint{} },
		"stream":     func(s *runtime.CommandSpec) { s.Output.Streaming = &runtime.StreamingHint{} },
		"chain": func(s *runtime.CommandSpec) {
			s.Params = append([]runtime.ParamSpec(nil), target.Params...)
			s.Params[0].Resolve = &runtime.ResolutionSpec{}
		},
	} {
		src := source
		change(&src)
		if compile(src, target, valid) == nil {
			t.Errorf("accepted %s", label)
		}
	}
}
