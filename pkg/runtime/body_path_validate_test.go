package runtime

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/lathe-cli/lathe/internal/testutil"
)

func TestValidateSetBodyPaths_CyclicRefsAllOfMapsArraysAndFileEscapeHatch(t *testing.T) {
	defs := map[string]*SchemaSpec{
		"VmWhereInput": {
			Type: "object",
			Properties: map[string]*SchemaSpec{
				"id":      {Type: "string"},
				"name":    {Type: "string"},
				"cluster": {Ref: "#/$defs/ClusterWhereInput"},
				"AND":     {Type: "array", Items: &SchemaSpec{Ref: "#/$defs/VmWhereInput"}},
			},
		},
		"ClusterWhereInput": {
			Type: "object",
			Properties: map[string]*SchemaSpec{
				"id":   {Type: "string"},
				"name": {Type: "string"},
				"vms":  {Ref: "#/$defs/VmWhereInput"},
			},
		},
	}
	spec := CommandSpec{
		Group: "VM", Use: "get-vms", Method: "POST", PathTpl: "/get-vms",
		Mutation: MutationRead,
		RequestBody: &RequestBody{
			Required:    true,
			EmptyObject: true,
			MediaType:   "application/json",
			Schema: &SchemaSpec{
				Type: "object",
				Properties: map[string]*SchemaSpec{
					"first":  {Type: "integer"},
					"where":  {Ref: "#/$defs/VmWhereInput"},
					"labels": {Type: "object", AdditionalProperties: &AdditionalPropertiesSpec{Schema: &SchemaSpec{Type: "string"}}},
					"meta":   {Type: "object", AdditionalProperties: &AdditionalPropertiesSpec{Allowed: true}},
					"extra":  {Type: "object"},
				},
			},
			Defs: defs,
		},
	}

	_, err := InvokeOperation(context.Background(), spec, OperationInput{
		BodyStringSets: []string{"where.cluser.name=secret-prod-value"},
	}, OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
	var le *LatheError
	testutil.Require(t, errors.As(err, &le) && le.Code == CodeUsage && le.ExitCode == ExitUsage, "err = %#v", err)
	testutil.Check(t, strings.Contains(le.Detail, "cluser") && strings.Contains(le.Detail, "cluster") && !strings.Contains(le.Detail, "secret-prod-value"), "detail = %q", le.Detail)

	_, err = InvokeOperation(context.Background(), spec, OperationInput{
		BodyStringSets: []string{"where.cluster.name=prod", "where.AND[0].cluster.id=c1", "labels.env=prod", "meta.any.deep=ok", "extra.freeform=ok"},
	}, OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
	testutil.NoError(t, err)

	_, err = InvokeOperation(context.Background(), spec, OperationInput{
		HasFile:  true,
		FileBody: []byte(`{"where":{"future_server_field":"ok"}}`),
	}, OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
	testutil.NoError(t, err)

	_, err = InvokeOperation(context.Background(), spec, OperationInput{
		BodyStringSets: []string{"where.AND.name=bad"},
	}, OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
	testutil.Require(t, errors.As(err, &le) && le.Code == CodeUsage && strings.Contains(le.Detail, "where.AND[0].name"), "unindexed array err = %#v", err)

	allOfSpec := CommandSpec{
		Group: "Items", Use: "create", Method: "POST", PathTpl: "/items",
		RequestBody: &RequestBody{
			MediaType: "application/json",
			Schema: &SchemaSpec{
				AllOf: []*SchemaSpec{
					{Type: "object", Properties: map[string]*SchemaSpec{"id": {Type: "string"}}},
					{Type: "object", Properties: map[string]*SchemaSpec{"name": {Type: "string"}}},
					{Required: []string{"id"}},
				},
			},
		},
	}
	_, err = InvokeOperation(context.Background(), allOfSpec, OperationInput{
		BodyStringSets: []string{"id=1", "name=ok"},
	}, OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
	testutil.NoError(t, err)

	_, err = InvokeOperation(context.Background(), allOfSpec, OperationInput{
		BodyStringSets: []string{"id=1", "typo=bad"},
	}, OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
	testutil.Require(t, errors.As(err, &le) && le.Code == CodeUsage && strings.Contains(le.Detail, "typo"), "allOf typo err = %#v", err)

	arrSpec := CommandSpec{
		Group: "VM", Use: "create-vm", Method: "POST", PathTpl: "/create-vm",
		RequestBody: &RequestBody{
			MediaType: "application/json",
			Schema: &SchemaSpec{
				Type: "array",
				Items: &SchemaSpec{
					Type:       "object",
					Properties: map[string]*SchemaSpec{"name": {Type: "string"}},
				},
			},
		},
	}
	_, err = InvokeOperation(context.Background(), arrSpec, OperationInput{
		BodyStringSets: []string{"[0].nmae=vm1"},
	}, OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
	testutil.Require(t, errors.As(err, &le) && le.Code == CodeUsage && strings.Contains(le.Detail, "nmae"), "array typo err = %#v", err)

	runtimeSchemaSpec := CommandSpec{
		Group: "Apps", Use: "run", Method: "POST", PathTpl: "/apps/run",
		RequestBody: &RequestBody{
			MediaType:     "application/json",
			Schema:        &SchemaSpec{Type: "object", Properties: map[string]*SchemaSpec{"known": {Type: "string"}}},
			RuntimeSchema: &RuntimeSchemaSpec{ResponsePath: "schema"},
		},
	}
	_, _, _, err = resolveOperationRequest(runtimeSchemaSpec, OperationInput{BodyStringSets: []string{"dynamicField=ok"}}, ClientOptions{})
	testutil.NoError(t, err)
}

func TestGraphQLClosedVariablesAndInputObjectRejection(t *testing.T) {
	defs := map[string]*SchemaSpec{
		"AppFilter": {
			Type:                 "object",
			AdditionalProperties: &AdditionalPropertiesSpec{Allowed: false},
			Properties: map[string]*SchemaSpec{
				"name": {Type: "string", Nullable: true},
			},
		},
	}
	spec := CommandSpec{
		Group: "Apps", Use: "list", Method: "POST", PathTpl: "/graphql",
		RequestBody: &RequestBody{
			Required:  true,
			MediaType: "application/json",
			Template:  `{"query":"query list($first: Int, $filter: AppFilter, $custom: JSON) { list(first: $first, filter: $filter, custom: $custom) { id } }","variables":{}}`,
			MergePath: "variables",
			Schema: &SchemaSpec{
				Type:                 "object",
				AdditionalProperties: &AdditionalPropertiesSpec{Allowed: false},
				Properties: map[string]*SchemaSpec{
					"first":  {Type: "integer", Nullable: true},
					"filter": {Ref: "#/$defs/AppFilter", Nullable: true},
					"custom": {Nullable: true},
				},
			},
			Defs: defs,
		},
	}

	var le *LatheError
	_, err := InvokeOperation(context.Background(), spec, OperationInput{
		BodySets: []string{"firts=10"},
	}, OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
	testutil.Require(t, errors.As(err, &le) && le.Code == CodeUsage && strings.Contains(le.Detail, "firts"), "GraphQL --set root typo err = %#v", err)

	_, err = InvokeOperation(context.Background(), spec, OperationInput{
		HasFile:  true,
		FileBody: []byte(`{"firts":10}`),
	}, OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
	testutil.Require(t, errors.As(err, &le) && le.Code == CodeUsage && strings.Contains(le.Detail, "#/variables/firts"), "GraphQL --file root typo err = %#v", err)

	_, err = InvokeOperation(context.Background(), spec, OperationInput{
		HasFile:  true,
		FileBody: []byte(`{"filter":{"cluser":"secret-val"}}`),
	}, OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
	testutil.Require(t, errors.As(err, &le) && le.Code == CodeUsage && strings.Contains(le.Detail, "#/variables/filter/cluser") && !strings.Contains(le.Detail, "secret-val"), "GraphQL --file nested typo err = %#v", err)

	_, err = InvokeOperation(context.Background(), spec, OperationInput{
		HasFile:  true,
		FileBody: []byte(`{"first":5,"filter":{"name":"demo"},"custom":{"nested":{"any":true}}}`),
	}, OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
	testutil.NoError(t, err)

	_, err = InvokeOperation(context.Background(), spec, OperationInput{
		BodyStringSets: []string{"custom.deep.key=ok"},
	}, OperationOptions{Hostname: "http://127.0.0.1:1", DryRun: true})
	testutil.NoError(t, err)
}
