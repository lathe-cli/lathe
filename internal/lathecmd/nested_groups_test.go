package lathecmd

import (
	"github.com/lathe-cli/lathe/internal/codegen/app"
	"github.com/lathe-cli/lathe/pkg/config"
	"github.com/lathe-cli/lathe/pkg/runtime"
	"testing"
)

func TestNestedGroupWorkflowReferences(t *testing.T) {
	modules := []app.Module{{Source: "core", CLIName: "core", Flat: true, Specs: []runtime.CommandSpec{{Group: "iam/roles", Use: "list", OperationID: "listRoles", Method: "GET", PathTpl: "/roles"}}}}
	for _, reference := range []string{"core iam roles list", "core.iam.roles.list", "iam roles list", "iam.roles.list", "core.listRoles"} {
		manifest := workflowManifestWithSteps([]config.WorkflowStep{{ID: "roles", Uses: reference}})
		specs, err := buildWorkflowSpecs(manifest, modules, nil)
		if err != nil || len(specs) != 1 || specs[0].Steps[0].Operation.PathTpl != "/roles" {
			t.Fatalf("%s => %+v %v", reference, specs, err)
		}
	}
}
