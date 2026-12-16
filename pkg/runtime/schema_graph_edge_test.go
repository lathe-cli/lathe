package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/lathe-cli/lathe/internal/testutil"
)

func TestBrainTrustFixes_GraphQLRequiredSetOnlyOptionalEmptyObjectAndNumberPrecisionZero(t *testing.T) {
	gqlSpec := CommandSpec{
		Group: "Rules", Use: "apply", Method: "POST", PathTpl: "/graphql",
		RequestBody: &RequestBody{
			Required:      true,
			MediaType:     "application/json",
			Template:      `{"query":"mutation apply($rules: [RuleInput!]!) { apply(rules: $rules) }","variables":{}}`,
			MergePath:     "variables",
			SetOnlyFields: []string{"rules"},
			Schema: &SchemaSpec{
				Type:     "object",
				Required: []string{"rules"},
				Properties: map[string]*SchemaSpec{
					"rules": {
						Type: "array",
						Items: &SchemaSpec{
							Type:       "object",
							Required:   []string{"field"},
							Properties: map[string]*SchemaSpec{"field": {Type: "string"}},
						},
					},
				},
			},
		},
	}
	res, err := InvokeOperation(context.Background(), gqlSpec, OperationInput{
		BodyStringSets: []string{"rules[0].field=status"},
	}, OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
	testutil.Require(t, err == nil, "GraphQL required set_only_fields --set-str failed: %v", err)
	bodyJSON, err := json.Marshal(res.DryRun.Body)
	testutil.NoError(t, err)
	testutil.Check(t, strings.Contains(string(bodyJSON), `"rules":[{"field":"status"}]`), "dry-run body = %s", bodyJSON)

	_, err = InvokeOperation(context.Background(), gqlSpec, OperationInput{}, OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
	testutil.Require(t, err != nil, "GraphQL missing required set_only_fields must fail")

	optEmptySpec := CommandSpec{
		Group: "VM", Use: "list", Method: "POST", PathTpl: "/get-vms",
		Mutation: MutationRead,
		RequestBody: &RequestBody{
			Required:    false,
			EmptyObject: true,
			MediaType:   "application/json",
			Schema:      &SchemaSpec{Type: "object", Properties: map[string]*SchemaSpec{"first": {Type: "integer"}}},
		},
	}
	optRes, err := InvokeOperation(context.Background(), optEmptySpec, OperationInput{}, OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
	testutil.Require(t, err == nil, "optional EmptyObject failed: %v", err)
	optBodyJSON, err := json.Marshal(optRes.DryRun.Body)
	testutil.NoError(t, err)
	testutil.Check(t, string(optBodyJSON) == "{}", "optional EmptyObject body = %s, want {}", optBodyJSON)

	numRows := []byte(`[{"count":1234.56}]`)
	var buf bytes.Buffer
	testutil.NoError(t, renderTable(numRows, &buf, OutputHints{
		DefaultColumns: []string{"count"},
		ColumnFormats: map[string]ColumnFormat{
			"count": {Kind: "number", Grouping: true, MaxFractionDigits: 0},
		},
	}))
	testutil.Check(t, strings.Contains(buf.String(), "1,235") && !strings.Contains(buf.String(), "1,234.56"), "number precision 0 table = %s", buf.String())
}
