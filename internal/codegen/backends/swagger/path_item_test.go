package swagger

import (
	"testing"
)

func TestPathParametersAndAllMethods(t *testing.T) {
	mod := parseInput(t, `{"swagger":"2.0","paths":{"/items/{id}":{"parameters":[{"in":"path","name":"id","type":"string","required":true},{"in":"query","name":"limit","type":"integer","default":10}],"get":{"operationId":"Get","parameters":[{"in":"query","name":"limit","type":"integer","default":20}],"responses":{"200":{}}},"head":{"operationId":"Head","responses":{"200":{}}},"options":{"operationId":"Options","responses":{"200":{}}}}}}`, ".json")
	if len(mod.Operations) != 3 {
		t.Fatalf("operations: %+v", mod.Operations)
	}
	for _, op := range mod.Operations {
		if len(op.Parameters) != 2 {
			t.Fatalf("%s parameters: %+v", op.Method, op.Parameters)
		}
		values := map[string]string{}
		for _, p := range op.Parameters {
			values[p.In+":"+p.Name] = p.Default
		}
		if _, ok := values["path:id"]; !ok {
			t.Fatal("missing inherited path parameter")
		}
		want := "10"
		if op.Method == "GET" {
			want = "20"
		}
		if values["query:limit"] != want {
			t.Fatalf("%s limit: %s", op.Method, values["query:limit"])
		}
	}
}
