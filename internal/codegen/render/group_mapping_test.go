package render

import (
	"testing"

	"github.com/lathe-cli/lathe/internal/codegen/normalize"
	"github.com/lathe-cli/lathe/internal/codegen/rawir"
	"github.com/lathe-cli/lathe/internal/overlay"
	"github.com/lathe-cli/lathe/pkg/runtime"
)

func TestGroupMappingPreservesNamesAndOverlayPrecedence(t *testing.T) {
	specs := normalize.Normalize(&rawir.RawModule{
		Name: "api", GroupDescriptions: map[string]string{"Platform": "Manage products"},
		Operations: []rawir.RawOperation{{OperationID: "Platform_Create", Group: "Platform", Method: "POST", Path: "/products"}},
	})
	mapped, err := RemapGroups(specs, map[string]string{"Platform": "products"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if mapped[0].Group != "products" || mapped[0].Use != "create" || mapped[0].GroupShort != "Manage products" || specs[0].Group != "Platform" {
		t.Fatalf("mapped = %+v, original = %+v", mapped, specs)
	}
	merged, err := MergeOverlayModule(mapped, overlay.Module{
		Commands: map[string]overlay.Override{"create": {Group: "custom"}},
		Groups:   map[string]overlay.GroupOverride{"custom": {Short: "Custom operations"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if merged[0].Group != "custom" || merged[0].GroupShort != "Custom operations" {
		t.Fatalf("overlay result = %+v", merged)
	}
}

func TestGroupMappingRejectsNewConflicts(t *testing.T) {
	specs := []runtime.CommandSpec{{Group: "A", Use: "list"}, {Group: "B", Use: "list"}}
	if _, err := RemapGroups(specs, map[string]string{"A": "B"}, nil); err == nil {
		t.Fatal("mapping accepted conflicting command paths")
	}
	if _, err := RemapGroups(specs, map[string]string{"Missing": "new"}, nil); err == nil {
		t.Fatal("mapping accepted an unmatched source group")
	}
	specs[1].Use = "get"
	specs[0].GroupShort = "First description"
	specs[1].GroupShort = "Second description"
	if _, err := RemapGroups(specs, map[string]string{"A": "B"}, nil); err == nil {
		t.Fatal("mapping accepted conflicting group descriptions")
	}
	mapped, err := RemapGroups(specs, map[string]string{"A": "B"}, map[string]overlay.GroupOverride{"B": {Short: "Merged group"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, spec := range mapped {
		if spec.Group != "B" || spec.GroupShort != "Merged group" {
			t.Fatalf("mapped = %+v", mapped)
		}
	}
}
