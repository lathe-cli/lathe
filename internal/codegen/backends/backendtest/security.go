package backendtest

import (
	"reflect"
	"testing"

	"github.com/lathe-cli/lathe/internal/testutil"
	"github.com/lathe-cli/lathe/pkg/runtime"
)

func CheckSecuritySemantics(t *testing.T, version string, parse func(*testing.T, string) []runtime.CommandSpec) {
	cases := []struct {
		name              string
		documentSecurity  string
		operationSecurity string
		wantUnspecified   bool
		wantPublic        bool
		wantRequirements  int
		wantScopes        []string
	}{
		{name: "absent is unspecified", wantUnspecified: true},
		{name: "document inherited", documentSecurity: `,"security":[{"oauth":["read"]}]`, wantScopes: []string{"read"}, wantRequirements: 1},
		{name: "document empty is public", documentSecurity: `,"security":[]`, wantPublic: true},
		{name: "operation empty is public", documentSecurity: `,"security":[{"oauth":["read"]}]`, operationSecurity: `,"security":[]`, wantPublic: true},
		{name: "anonymous entry only", operationSecurity: `,"security":[{}]`, wantPublic: true, wantRequirements: 1},
		{name: "anonymous and named alternative", operationSecurity: `,"security":[{},{"oauth":["read"]}]`, wantPublic: true, wantScopes: []string{"read"}, wantRequirements: 2},
		{name: "operation overrides document", documentSecurity: `,"security":[{"oauth":["read"]}]`, operationSecurity: `,"security":[{"oauth":["write"]}]`, wantScopes: []string{"write"}, wantRequirements: 1},
		{name: "operation declared without document", operationSecurity: `,"security":[{"oauth":["write"]}]`, wantScopes: []string{"write"}, wantRequirements: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			input := "{" + version + tc.documentSecurity + `,"paths":{"/health":{"get":{"operationId":"Health_Get"` + tc.operationSecurity + `,"responses":{"200":{}}}}}}`
			security := parse(t, input)[0].Security
			if tc.wantUnspecified {
				testutil.Require(t, security == nil, "security = %#v, want nil so the runtime keeps requiring auth", security)
				return
			}
			testutil.Require(t, security != nil && security.Public == tc.wantPublic && reflect.DeepEqual(security.Scopes, tc.wantScopes), "security = %#v, want public=%t scopes=%v", security, tc.wantPublic, tc.wantScopes)
			testutil.Require(t, len(security.Requirements) == tc.wantRequirements, "security requirement count = %d, want %d", len(security.Requirements), tc.wantRequirements)
		})
	}
}
