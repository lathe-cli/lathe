package graphql

import (
	"maps"
	"strings"

	"github.com/lathe-cli/lathe/internal/codegen/normalize"
	"github.com/lathe-cli/lathe/internal/codegen/rawir"
	"github.com/vektah/gqlparser/v2/ast"
)

const (
	maxGraphQLAutoInputFields = 64
	maxGraphQLAutoParams      = 64
)

func (g *generator) collectVariableParamsForArg(arg *ast.ArgumentDefinition, defaults map[string]any, params *[]rawir.RawParameter, setOnly *[]string) {
	def := g.schema.Types[arg.Type.Name()]
	required := arg.Type.NonNull && arg.DefaultValue == nil
	if def != nil && def.IsLeafType() {
		*params = append(*params, leafParameter(arg.Name, arg.Description, arg.Type, def, required))
		return
	}
	if def != nil && def.Kind == ast.InputObject {
		if arg.Type.Elem != nil {
			*setOnly = append(*setOnly, arg.Name)
			return
		}
		g.collectInputObjectParams(arg.Name, arg.Type, required, defaults, map[string]bool{}, params, setOnly)
	}
}

func (g *generator) collectInputObjectParams(prefix string, typ *ast.Type, required bool, defaults map[string]any, onPath map[string]bool, params *[]rawir.RawParameter, setOnly *[]string) {
	def := g.schema.Types[typ.Name()]
	if def == nil || def.Kind != ast.InputObject || typ.Elem != nil {
		return
	}
	if onPath[def.Name] {
		*setOnly = append(*setOnly, prefix)
		return
	}
	if required {
		setDefaultObject(defaults, prefix)
	}
	if len(def.Fields) > maxGraphQLAutoInputFields || len(*params) >= maxGraphQLAutoParams {
		*setOnly = append(*setOnly, prefix)
		return
	}

	next := maps.Clone(onPath)
	next[def.Name] = true
	for _, field := range def.Fields {
		name := prefix + "." + field.Name
		fieldRequired := required && field.Type.NonNull && field.DefaultValue == nil
		fieldDef := g.schema.Types[field.Type.Name()]
		if fieldDef != nil && fieldDef.IsLeafType() {
			if len(*params) >= maxGraphQLAutoParams {
				*setOnly = append(*setOnly, name)
				continue
			}
			*params = append(*params, leafParameter(name, field.Description, field.Type, fieldDef, fieldRequired))
			continue
		}
		if fieldDef != nil && fieldDef.Kind == ast.InputObject {
			if field.Type.Elem != nil {
				*setOnly = append(*setOnly, name)
				continue
			}
			g.collectInputObjectParams(name, field.Type, fieldRequired, defaults, next, params, setOnly)
		}
	}
}

func leafParameter(name, description string, typ *ast.Type, def *ast.Definition, required bool) rawir.RawParameter {
	return rawir.RawParameter{
		Name: name, In: "variable", Required: required,
		Type: rawType(typ), Description: description,
		Enum: enumValues(typ, def), ItemEnum: itemEnumValues(typ, def),
	}
}

func dedupeVariableParams(params []rawir.RawParameter, setOnly []string) ([]rawir.RawParameter, []string) {
	chosen := map[string]int{}
	dropped := make([]bool, len(params))
	for i, p := range params {
		flag := normalize.VariableFlagName(p.Name)
		prevIdx, exists := chosen[flag]
		if !exists {
			chosen[flag] = i
			continue
		}
		prevDepth := strings.Count(params[prevIdx].Name, ".")
		curDepth := strings.Count(p.Name, ".")
		if curDepth < prevDepth {
			dropped[prevIdx] = true
			setOnly = append(setOnly, params[prevIdx].Name)
			chosen[flag] = i
		} else {
			dropped[i] = true
			setOnly = append(setOnly, p.Name)
		}
	}
	var kept []rawir.RawParameter
	for i, p := range params {
		if !dropped[i] {
			kept = append(kept, p)
		}
	}
	var uniqueSetOnly []string
	seen := map[string]bool{}
	for _, name := range setOnly {
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		uniqueSetOnly = append(uniqueSetOnly, name)
	}
	return kept, uniqueSetOnly
}

func (g *generator) variableSchema(typ *ast.Type) *rawir.RawSchema {
	if typ == nil {
		return nil
	}
	if typ.Elem != nil {
		item := g.variableSchema(typ.Elem)
		return &rawir.RawSchema{Nullable: !typ.NonNull, AnyOf: []*rawir.RawSchema{{Type: "array", Items: item}, item}}
	}
	def := g.schema.Types[typ.Name()]
	if def == nil {
		return &rawir.RawSchema{Nullable: !typ.NonNull}
	}
	if def.IsLeafType() {
		schema := &rawir.RawSchema{Nullable: !typ.NonNull}
		if def.Kind == ast.Enum {
			schema.Type = "string"
			schema.Enum = enumDefValues(def)
		} else {
			switch typ.Name() {
			case "String", "Int", "Float", "Boolean":
				schema.Type = scalarType(typ)
			case "ID":
				schema.AnyOf = []*rawir.RawSchema{{Type: "string"}, {Type: "integer"}}
			}
		}
		return schema
	}
	if def.Kind != ast.InputObject {
		return &rawir.RawSchema{Type: "object", Nullable: !typ.NonNull}
	}
	if !g.schemaStarted[def.Name] {
		g.schemaStarted[def.Name] = true
		obj := &rawir.RawSchema{
			Type:                 "object",
			Description:          def.Description,
			Properties:           map[string]*rawir.RawSchema{},
			AdditionalProperties: &rawir.RawAdditionalProperties{Allowed: false},
		}
		for _, field := range def.Fields {
			fieldSchema := g.variableSchema(field.Type)
			if fieldSchema != nil {
				if field.Description != "" && fieldSchema.Description == "" {
					fieldSchema.Description = field.Description
				}
				obj.Properties[field.Name] = fieldSchema
			}
			if field.Type.NonNull && field.DefaultValue == nil {
				obj.Required = append(obj.Required, field.Name)
			}
		}
		g.schemas[def.Name] = obj
	}
	return &rawir.RawSchema{Ref: rawir.RefPrefix + def.Name, Nullable: !typ.NonNull}
}

func rawType(t *ast.Type) string {
	if t.Elem != nil {
		return scalarType(t.Elem) + "-array"
	}
	return scalarType(t)
}

func scalarType(t *ast.Type) string {
	switch t.Name() {
	case "Int":
		return "integer"
	case "Float":
		return "number"
	case "Boolean":
		return "boolean"
	default:
		return "string"
	}
}

func enumValues(typ *ast.Type, def *ast.Definition) []string {
	if typ.Elem != nil {
		return nil
	}
	return enumDefValues(def)
}

func itemEnumValues(typ *ast.Type, def *ast.Definition) []string {
	if typ.Elem == nil {
		return nil
	}
	return enumDefValues(def)
}

func enumDefValues(def *ast.Definition) []string {
	if def == nil || def.Kind != ast.Enum {
		return nil
	}
	values := make([]string, 0, len(def.EnumValues))
	for _, v := range def.EnumValues {
		values = append(values, v.Name)
	}
	return values
}

func setDefaultObject(root map[string]any, path string) {
	current := root
	parts := strings.Split(path, ".")
	for _, part := range parts {
		next, ok := current[part].(map[string]any)
		if !ok {
			next = map[string]any{}
			current[part] = next
		}
		current = next
	}
}
