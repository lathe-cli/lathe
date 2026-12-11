package openapi3

import (
	"reflect"
	"testing"

	"github.com/lathe-cli/lathe/internal/sourceconfig"
)

func TestExposeTagsAndIDs(t *testing.T) {
	input := `{"paths":{
"/platform":{"get":{"operationId":"Platform_List","tags":["Platform","Shared"],"responses":{}}},
"/account":{"get":{"operationId":"Account_Get","tags":["Account"],"responses":{}}},
"/excluded":{"get":{"operationId":"Other_Get","tags":["Other"],"parameters":[{"$ref":"#/components/parameters/Missing"}],"responses":{}}}
}}`
	for _, tc := range []struct {
		tag string
		ids []string
	}{
		{"Platform", []string{"Account_Get"}},
		{"Shared", []string{"Account_Get"}},
		{"Platform", []string{"Account_Get", "Platform_List"}},
	} {
		t.Run(tc.tag, func(t *testing.T) {
			mod, err := parseInput(t, input, ".json", &sourceconfig.OpenAPIExpose{
				Tags: []string{tc.tag}, OperationIDs: tc.ids,
			})
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]string{}
			for _, op := range mod.Operations {
				got[op.OperationID] = op.Group
			}
			if len(mod.Operations) != 2 || !reflect.DeepEqual(got, map[string]string{"Account_Get": "Account", "Platform_List": "Platform"}) {
				t.Fatalf("operations = %+v", mod.Operations)
			}
		})
	}
	if _, err := parseInput(t, input, ".json", &sourceconfig.OpenAPIExpose{Tags: []string{"platform"}}); err == nil {
		t.Fatal("unmatched tag accepted")
	}
	if _, err := parseInput(t, input, ".json", &sourceconfig.OpenAPIExpose{Tags: []string{"Other"}}); err == nil {
		t.Fatal("selected operation with unresolved reference accepted")
	}
}
