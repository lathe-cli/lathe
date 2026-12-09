package openapi3

import (
	"github.com/lathe-cli/lathe/internal/sourceconfig"
	"github.com/lathe-cli/lathe/internal/testutil"
	"testing"
)

func TestNullPathItems(t *testing.T) {
	for _, security := range []string{"", `,"security":[{"bearer":[]}]`} {
		input := `{"openapi":"3.0.0","info":{"title":"x","version":"1"},"paths":{"/x":null,"/ok":{"get":{"operationId":"List","responses":{"200":{}}}}}` + security + `}`
		mod, err := parseInput(t, input, ".json", &sourceconfig.OpenAPIExpose{OperationIDs: []string{"List"}})
		testutil.NoError(t, err)
		if len(mod.Operations) != 1 || mod.Operations[0].OperationID != "List" {
			t.Fatalf("operations: %+v", mod.Operations)
		}
	}
}
