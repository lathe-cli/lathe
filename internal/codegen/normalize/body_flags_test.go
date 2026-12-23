package normalize

import (
	"strings"
	"testing"

	"github.com/lathe-cli/lathe/pkg/runtime"

	"github.com/lathe-cli/lathe/internal/testutil"
)

func TestExpandJSONBodyFlags(t *testing.T) {
	spec := runtime.CommandSpec{
		Use:    "replace-limits",
		Method: "PATCH",
		Params: []runtime.ParamSpec{{Name: "id", Flag: "id", Argument: "key-id", In: runtime.InPath, GoType: "string", Required: true}},
		RequestBody: &runtime.RequestBody{
			Required:  true,
			MediaType: "application/json",
			Schema: &runtime.SchemaSpec{
				Type: "object",
				Properties: map[string]*runtime.SchemaSpec{
					"maxBudgetUsd":        {Type: "number", Nullable: true},
					"budgetDuration":      {Type: "string", Nullable: true, Enum: []string{"daily", "weekly", "monthly"}},
					"rpmLimit":            {Type: "integer", Nullable: true},
					"allowedModels":       {Type: "array", Nullable: true, Items: &runtime.SchemaSpec{Type: "string", Enum: []string{"model-a", "model-b"}}},
					"expiresAt":           {Type: "string", Format: "date-time", Nullable: true},
					"maxParallelRequests": {Type: "integer", Nullable: true},
				},
			},
		},
	}
	got, setOnly, err := ExpandJSONBodyFlags(spec)
	testutil.Require(t, err == nil, "%v", err)
	testutil.Require(t, len(setOnly) == 0, "setOnly = %#v, want empty", setOnly)
	byName := map[string]runtime.ParamSpec{}
	for _, param := range got {
		byName[param.Name] = param
		testutil.Check(t, param.In == runtime.InBody, "%s In = %q", param.Name, param.In)
		testutil.Check(t, !param.Required, "%s unexpectedly required", param.Name)
	}
	testutil.Require(t, byName["maxBudgetUsd"].Flag == "max-budget-usd" && byName["maxBudgetUsd"].GoType == "float64", "maxBudgetUsd = %+v", byName["maxBudgetUsd"])
	testutil.Require(t, byName["budgetDuration"].Flag == "budget-duration" && equalStrings(byName["budgetDuration"].Enum, []string{"daily", "weekly", "monthly"}), "budgetDuration = %+v", byName["budgetDuration"])
	testutil.Require(t, byName["rpmLimit"].GoType == "int64", "rpmLimit = %+v", byName["rpmLimit"])
	testutil.Require(t, byName["allowedModels"].GoType == "[]string" && equalStrings(byName["allowedModels"].ItemEnum, []string{"model-a", "model-b"}), "allowedModels = %+v", byName["allowedModels"])
	testutil.Require(t, byName["expiresAt"].Format == "date-time", "expiresAt = %+v", byName["expiresAt"])
}

func TestExpandJSONBodyFlags_RequiredAndCollision(t *testing.T) {
	spec := runtime.CommandSpec{
		Use:    "create",
		Params: []runtime.ParamSpec{{Name: "file", Flag: "file", In: runtime.InQuery, GoType: "string"}},
		RequestBody: &runtime.RequestBody{
			MediaType: "application/json",
			Schema: &runtime.SchemaSpec{
				Type:       "object",
				Required:   []string{"name"},
				Properties: map[string]*runtime.SchemaSpec{"name": {Type: "string"}, "file": {Type: "string"}},
			},
		},
	}
	if _, _, err := ExpandJSONBodyFlags(spec); err == nil || !strings.Contains(err.Error(), "conflicts") {
		t.Fatalf("error = %v, want flag conflict", err)
	}
	spec.Params = nil
	spec.RequestBody.Schema.Properties = map[string]*runtime.SchemaSpec{"name": {Type: "string"}, "enabled": {Type: "boolean"}}
	got, _, err := ExpandJSONBodyFlags(spec)
	testutil.Require(t, err == nil, "%v", err)
	testutil.Require(t, len(got) == 2 && got[1].Name == "name" && got[1].Required && strings.Contains(got[1].Help, "required"), "params = %#v", got)
}

func TestExpandJSONBodyFlags_RejectsUnsupported(t *testing.T) {
	cases := []struct {
		name string
		spec runtime.CommandSpec
		want string
	}{
		{
			name: "only empty objects",
			spec: jsonBodySpec(&runtime.SchemaSpec{Type: "object", Properties: map[string]*runtime.SchemaSpec{"limits": {Type: "object"}}}),
			want: "no body properties support typed flags",
		},
		{
			name: "oneof",
			spec: jsonBodySpec(&runtime.SchemaSpec{Type: "object", Properties: map[string]*runtime.SchemaSpec{"value": {OneOf: []*runtime.SchemaSpec{{Type: "string"}, {Type: "integer"}}}}}),
			want: "oneOf/anyOf/allOf",
		},
		{
			name: "map",
			spec: jsonBodySpec(&runtime.SchemaSpec{Type: "object", Properties: map[string]*runtime.SchemaSpec{"labels": {Type: "object", AdditionalProperties: &runtime.AdditionalPropertiesSpec{Allowed: true}}}}),
			want: "maps",
		},
		{
			name: "graphql",
			spec: runtime.CommandSpec{RequestBody: &runtime.RequestBody{MediaType: "application/json", Template: `{"query":"q"}`, Schema: &runtime.SchemaSpec{Type: "object", Properties: map[string]*runtime.SchemaSpec{"name": {Type: "string"}}}}},
			want: "GraphQL",
		},
		{
			name: "multipart",
			spec: runtime.CommandSpec{RequestBody: &runtime.RequestBody{MediaType: "multipart/form-data", Schema: &runtime.SchemaSpec{Type: "object", Properties: map[string]*runtime.SchemaSpec{"name": {Type: "string"}}}}},
			want: "multipart",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := ExpandJSONBodyFlags(tc.spec)
			testutil.Require(t, err != nil && strings.Contains(err.Error(), tc.want), "error = %v, want %q", err, tc.want)
		})
	}
}

func TestExpandJSONBodyFlags_ExpandsObjectsButSkipsObjectArrays(t *testing.T) {
	spec := jsonBodySpec(&runtime.SchemaSpec{
		Type:     "object",
		Required: []string{"name"},
		Properties: map[string]*runtime.SchemaSpec{
			"name":   {Type: "string"},
			"limits": {Type: "object", Properties: map[string]*runtime.SchemaSpec{"maxBudgetUsd": {Type: "number"}}},
			"admins": {Type: "array", Items: &runtime.SchemaSpec{Type: "object", Properties: map[string]*runtime.SchemaSpec{"id": {Type: "string"}}}},
		},
	})
	got, setOnly, err := ExpandJSONBodyFlags(spec)
	testutil.Require(t, err == nil, "%v", err)
	testutil.Require(t, len(got) == 2 && got[1].Name == "name" && got[1].Required && got[0].Flag == "limits-max-budget-usd" && !got[0].Required, "params = %#v", got)
	testutil.Require(t, equalStrings(setOnly, []string{"admins"}), "setOnly = %#v", setOnly)
}

func TestExpandJSONBodyFlags_RecursiveRefs(t *testing.T) {
	mutualDefs := map[string]*runtime.SchemaSpec{
		"RecList": {
			Type:  "array",
			Items: &runtime.SchemaSpec{Ref: "#/$defs/RecList"},
		},
		"RecAnyOf": {
			AnyOf: []*runtime.SchemaSpec{
				{Ref: "#/$defs/RecAnyOf"},
				{Type: "null"},
			},
		},
		"RecAnyOfNullFirst": {
			AnyOf: []*runtime.SchemaSpec{
				{Type: "null"},
				{Ref: "#/$defs/RecAnyOfNullFirst"},
			},
		},
		"MutualA": {
			Type:  "array",
			Items: &runtime.SchemaSpec{Ref: "#/$defs/MutualB"},
		},
		"MutualB": {
			AnyOf: []*runtime.SchemaSpec{
				{Ref: "#/$defs/MutualA"},
				{Type: "null"},
			},
		},
		"AllOfWrap": {
			AllOf: []*runtime.SchemaSpec{{Ref: "#/$defs/MutualB"}},
		},
	}

	t.Run("degrades recursive fields to setOnly alongside scalar fields", func(t *testing.T) {
		ptrCycle := &runtime.SchemaSpec{Type: "array"}
		ptrCycle.Items = ptrCycle
		spec := runtime.CommandSpec{
			Use: "create",
			RequestBody: &runtime.RequestBody{
				MediaType: "application/json",
				Defs:      mutualDefs,
				Schema: &runtime.SchemaSpec{
					Type: "object",
					Properties: map[string]*runtime.SchemaSpec{
						"name":         {Type: "string"},
						"recList":      {Ref: "#/$defs/RecList"},
						"recAnyOf":     {Ref: "#/$defs/RecAnyOf"},
						"recNullFirst": {Ref: "#/$defs/RecAnyOfNullFirst"},
						"mutualA":      {Ref: "#/$defs/MutualA"},
						"mutualB":      {Ref: "#/$defs/MutualB"},
						"allOfWrap":    {Ref: "#/$defs/AllOfWrap"},
						"ptrCycle":     ptrCycle,
					},
				},
			},
		}
		got, setOnly, err := ExpandJSONBodyFlags(spec)
		testutil.Require(t, err == nil, "ExpandJSONBodyFlags: %v", err)
		testutil.Require(t, len(got) == 1 && got[0].Name == "name" && got[0].GoType == "string", "params = %#v", got)
		wantSetOnly := []string{"allOfWrap", "mutualA", "mutualB", "ptrCycle", "recAnyOf", "recList", "recNullFirst"}
		testutil.Require(t, equalStrings(setOnly, wantSetOnly), "setOnly = %#v, want %#v", setOnly, wantSetOnly)
	})

	t.Run("returns clear error when only recursive fields exist", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			ref  string
		}{
			{name: "items self ref", ref: "#/$defs/RecList"},
			{name: "nullable anyOf self ref", ref: "#/$defs/RecAnyOf"},
			{name: "mutual items and anyOf cycle", ref: "#/$defs/MutualA"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				spec := runtime.CommandSpec{
					Use: "create",
					RequestBody: &runtime.RequestBody{
						MediaType: "application/json",
						Defs:      mutualDefs,
						Schema: &runtime.SchemaSpec{
							Type:       "object",
							Properties: map[string]*runtime.SchemaSpec{"value": {Ref: tc.ref}},
						},
					},
				}
				_, _, err := ExpandJSONBodyFlags(spec)
				testutil.Require(t, err != nil && strings.Contains(err.Error(), "recursive schema references are not supported"), "error = %v", err)
			})
		}
	})

	t.Run("handles allowedPaths with recursive siblings and targets", func(t *testing.T) {
		spec := runtime.CommandSpec{
			Use: "create",
			RequestBody: &runtime.RequestBody{
				MediaType: "application/json",
				Defs:      mutualDefs,
				Schema: &runtime.SchemaSpec{
					Type: "object",
					Properties: map[string]*runtime.SchemaSpec{
						"name":    {Type: "string"},
						"recList": {Ref: "#/$defs/RecList"},
						"filter": {
							Type: "object",
							Properties: map[string]*runtime.SchemaSpec{
								"id":      {Type: "string"},
								"mutualA": {Ref: "#/$defs/MutualA"},
							},
						},
					},
				},
			},
		}
		got, setOnly, err := ExpandJSONBodyFlagsWithPaths(spec, []string{"name", "filter.*"})
		testutil.Require(t, err == nil, "ExpandJSONBodyFlagsWithPaths: %v", err)
		testutil.Require(t, len(got) == 2 && got[0].Flag == "filter-id" && got[1].Flag == "name", "params = %#v", got)
		testutil.Require(t, equalStrings(setOnly, []string{"filter", "recList"}), "setOnly = %#v", setOnly)

		_, _, err = ExpandJSONBodyFlagsWithPaths(spec, []string{"recList"})
		testutil.Require(t, err != nil && strings.Contains(err.Error(), "recursive schema references are not supported"), "error = %v", err)

		_, _, err = ExpandJSONBodyFlagsWithPaths(spec, []string{"filter.mutualA"})
		testutil.Require(t, err != nil && strings.Contains(err.Error(), "matched no supported body properties"), "error = %v", err)
	})

	t.Run("stops auto-expansion on allOf-wrapped recursive object refs", func(t *testing.T) {
		defs := map[string]*runtime.SchemaSpec{
			"SelfNode": {
				Type: "object",
				Properties: map[string]*runtime.SchemaSpec{
					"child": {AllOf: []*runtime.SchemaSpec{{Ref: "#/$defs/SelfNode"}}},
				},
			},
		}
		spec := runtime.CommandSpec{
			Use: "create",
			RequestBody: &runtime.RequestBody{
				MediaType: "application/json",
				Defs:      defs,
				Schema: &runtime.SchemaSpec{
					Type: "object",
					Properties: map[string]*runtime.SchemaSpec{
						"name": {Type: "string"},
						"node": {AllOf: []*runtime.SchemaSpec{{Ref: "#/$defs/SelfNode"}}},
					},
				},
			},
		}
		got, setOnly, err := ExpandJSONBodyFlags(spec)
		testutil.Require(t, err == nil, "ExpandJSONBodyFlags: %v", err)
		testutil.Require(t, len(got) == 1 && got[0].Name == "name", "params = %#v", got)
		testutil.Require(t, equalStrings(setOnly, []string{"node.child"}), "setOnly = %#v", setOnly)

		onlyRecursive := runtime.CommandSpec{
			Use: "create",
			RequestBody: &runtime.RequestBody{
				MediaType: "application/json",
				Defs:      defs,
				Schema: &runtime.SchemaSpec{
					Type: "object",
					Properties: map[string]*runtime.SchemaSpec{
						"node": {AllOf: []*runtime.SchemaSpec{{Ref: "#/$defs/SelfNode"}}},
					},
				},
			},
		}
		_, _, err = ExpandJSONBodyFlags(onlyRecursive)
		testutil.Require(t, err != nil && strings.Contains(err.Error(), "no body properties support typed flags"), "error = %v", err)
	})

	t.Run("preserves auto-expansion depth for non-recursive allOf-wrapped objects", func(t *testing.T) {
		defs := map[string]*runtime.SchemaSpec{
			"A": {Type: "object", Properties: map[string]*runtime.SchemaSpec{
				"x": {Type: "string"},
				"b": {AllOf: []*runtime.SchemaSpec{{Ref: "#/$defs/B"}}},
			}},
			"B": {Type: "object", Properties: map[string]*runtime.SchemaSpec{
				"y": {Type: "integer"},
				"c": {AllOf: []*runtime.SchemaSpec{{Ref: "#/$defs/C"}}},
			}},
			"C": {Type: "object", Properties: map[string]*runtime.SchemaSpec{
				"z": {Type: "boolean"},
				"d": {AllOf: []*runtime.SchemaSpec{{Ref: "#/$defs/D"}}},
			}},
			"D": {Type: "object", Properties: map[string]*runtime.SchemaSpec{
				"w": {Type: "string"},
			}},
		}
		spec := runtime.CommandSpec{
			Use: "create",
			RequestBody: &runtime.RequestBody{
				MediaType: "application/json",
				Defs:      defs,
				Schema: &runtime.SchemaSpec{
					Type: "object",
					Properties: map[string]*runtime.SchemaSpec{
						"name": {Type: "string"},
						"a":    {AllOf: []*runtime.SchemaSpec{{Ref: "#/$defs/A"}}},
					},
				},
			},
		}
		got, setOnly, err := ExpandJSONBodyFlags(spec)
		testutil.Require(t, err == nil, "ExpandJSONBodyFlags: %v", err)
		testutil.Require(t, len(setOnly) == 0, "setOnly = %#v, want empty", setOnly)
		flags := map[string]bool{}
		for _, p := range got {
			flags[p.Flag] = true
		}
		for _, want := range []string{"name", "a-x", "a-b-y", "a-b-c-z", "a-b-c-d-w"} {
			testutil.Require(t, flags[want], "missing flag %q in %v", want, flags)
		}
	})
}

func TestExpandJSONBodyFlags_PreservesNullableAnyOfAndScalarArrays(t *testing.T) {
	defs := map[string]*runtime.SchemaSpec{
		"Tag": {Type: "string", Enum: []string{"alpha", "beta"}},
		"NullableTags": {
			AnyOf: []*runtime.SchemaSpec{
				{Type: "array", Items: &runtime.SchemaSpec{Ref: "#/$defs/Tag"}},
				{Type: "null"},
			},
		},
	}
	spec := runtime.CommandSpec{
		Use: "update",
		RequestBody: &runtime.RequestBody{
			MediaType: "application/json",
			Defs:      defs,
			Schema: &runtime.SchemaSpec{
				Type: "object",
				Properties: map[string]*runtime.SchemaSpec{
					"title": {
						AnyOf: []*runtime.SchemaSpec{{Type: "string"}, {Type: "null"}},
					},
					"count": {
						AnyOf: []*runtime.SchemaSpec{{Type: "null"}, {Type: "integer"}},
					},
					"limit": {
						AnyOf: []*runtime.SchemaSpec{{Type: "integer"}, {Type: "string"}},
					},
					"tags": {
						Ref: "#/$defs/NullableTags",
					},
				},
			},
		},
	}
	got, setOnly, err := ExpandJSONBodyFlags(spec)
	testutil.Require(t, err == nil, "ExpandJSONBodyFlags: %v", err)
	testutil.Require(t, len(setOnly) == 0, "setOnly = %#v", setOnly)
	byName := map[string]runtime.ParamSpec{}
	for _, p := range got {
		byName[p.Name] = p
	}
	testutil.Require(t, byName["title"].GoType == "string", "title = %+v", byName["title"])
	testutil.Require(t, byName["count"].GoType == "int64", "count = %+v", byName["count"])
	testutil.Require(t, byName["limit"].GoType == "int64", "limit = %+v", byName["limit"])
	testutil.Require(t, byName["tags"].GoType == "[]string" && equalStrings(byName["tags"].ItemEnum, []string{"alpha", "beta"}), "tags = %+v", byName["tags"])
}

func TestJSONBodyItemEnum_RecursiveAndNullable(t *testing.T) {
	defs := map[string]*runtime.SchemaSpec{
		"Tag": {Type: "string", Enum: []string{"a", "b"}},
		"NullableTags": {
			AnyOf: []*runtime.SchemaSpec{
				{Type: "array", Items: &runtime.SchemaSpec{Ref: "#/$defs/Tag"}},
				{Type: "null"},
			},
		},
		"WrappedNullableTags": {
			AnyOf: []*runtime.SchemaSpec{
				{Type: "null"},
				{Ref: "#/$defs/NullableTags"},
			},
		},
		"NullableItemArray": {
			Type: "array",
			Items: &runtime.SchemaSpec{
				AnyOf: []*runtime.SchemaSpec{
					{Ref: "#/$defs/Tag"},
					{Type: "null"},
				},
			},
		},
		"RecAnyOf": {
			AnyOf: []*runtime.SchemaSpec{
				{Ref: "#/$defs/RecAnyOf"},
				{Type: "null"},
			},
		},
		"RecList": {
			Type:  "array",
			Items: &runtime.SchemaSpec{Ref: "#/$defs/RecList"},
		},
		"MutualA": {
			Type:  "array",
			Items: &runtime.SchemaSpec{Ref: "#/$defs/MutualB"},
		},
		"MutualB": {
			AnyOf: []*runtime.SchemaSpec{
				{Ref: "#/$defs/MutualA"},
				{Type: "null"},
			},
		},
		"RecItemArray": {
			Type:  "array",
			Items: &runtime.SchemaSpec{Ref: "#/$defs/RecAnyOf"},
		},
	}

	testutil.Require(t, equalStrings(jsonBodyItemEnum(&runtime.SchemaSpec{Ref: "#/$defs/NullableTags"}, defs), []string{"a", "b"}), "NullableTags enum mismatch")
	testutil.Require(t, equalStrings(jsonBodyItemEnum(&runtime.SchemaSpec{Ref: "#/$defs/WrappedNullableTags"}, defs), []string{"a", "b"}), "WrappedNullableTags enum mismatch")
	testutil.Require(t, jsonBodyItemEnum(&runtime.SchemaSpec{Ref: "#/$defs/NullableItemArray"}, defs) == nil, "NullableItemArray should return nil")
	testutil.Require(t, jsonBodyItemEnum(&runtime.SchemaSpec{Ref: "#/$defs/RecAnyOf"}, defs) == nil, "RecAnyOf should return nil")
	testutil.Require(t, jsonBodyItemEnum(&runtime.SchemaSpec{Ref: "#/$defs/RecList"}, defs) == nil, "RecList should return nil")
	testutil.Require(t, jsonBodyItemEnum(&runtime.SchemaSpec{Ref: "#/$defs/MutualA"}, defs) == nil, "MutualA should return nil")
	testutil.Require(t, jsonBodyItemEnum(&runtime.SchemaSpec{Ref: "#/$defs/MutualB"}, defs) == nil, "MutualB should return nil")
	testutil.Require(t, jsonBodyItemEnum(&runtime.SchemaSpec{Ref: "#/$defs/RecItemArray"}, defs) == nil, "RecItemArray should return nil")
}

func jsonBodySpec(schema *runtime.SchemaSpec) runtime.CommandSpec {
	return runtime.CommandSpec{RequestBody: &runtime.RequestBody{MediaType: "application/json", Schema: schema}}
}

func equalStrings(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range want {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}
