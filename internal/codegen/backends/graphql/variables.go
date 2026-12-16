package graphql

import (
	"maps"
	"strings"
	"unicode"

	"github.com/lathe-cli/lathe/internal/codegen/rawir"
	"github.com/vektah/gqlparser/v2/ast"
)

const (
	maxGraphQLAutoInputFields = 64
	maxGraphQLAutoParams      = 64
)

func (g *generator) collectVariableParamsForArg(arg *ast.ArgumentDefinition, defaults map[string]any, params *[]rawir.RawParameter, setOnly *[]string) {
	def := g.schema.Types[arg.Type.Name()]
	if def != nil && def.IsLeafType() {
		*params = append(*params, rawir.RawParameter{
			Name:        arg.Name,
			In:          "variable",
			Required:    arg.Type.NonNull && arg.DefaultValue == nil,
			Type:        rawType(arg.Type),
			Description: arg.Description,
			Enum:        enumValues(arg.Type, def),
			ItemEnum:    itemEnumValues(arg.Type, def),
		})
		return
	}
	if def != nil && def.Kind == ast.InputObject {
		if arg.Type.Elem != nil {
			*setOnly = append(*setOnly, arg.Name)
			return
		}
		g.collectInputObjectParams(arg.Name, arg.Type, arg.Type.NonNull && arg.DefaultValue == nil, defaults, map[string]bool{}, params, setOnly)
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
			*params = append(*params, rawir.RawParameter{
				Name:        name,
				In:          "variable",
				Required:    fieldRequired,
				Type:        rawType(field.Type),
				Description: field.Description,
				Enum:        enumValues(field.Type, fieldDef),
				ItemEnum:    itemEnumValues(field.Type, fieldDef),
			})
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

func dedupeVariableParams(params []rawir.RawParameter, setOnly []string) ([]rawir.RawParameter, []string) {
	chosen := map[string]int{}
	dropped := make([]bool, len(params))
	for i, p := range params {
		flag := graphqlVariableFlagName(p.Name)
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

func graphqlVariableFlagName(name string) string {
	runes := []rune(name)
	var kebab []rune
	for i, r := range runes {
		if i > 0 && unicode.IsUpper(r) {
			prev := runes[i-1]
			var next rune
			if i+1 < len(runes) {
				next = runes[i+1]
			}
			if unicode.IsLower(prev) || (unicode.IsUpper(prev) && next != 0 && unicode.IsLower(next)) {
				kebab = append(kebab, '-')
			}
		}
		kebab = append(kebab, unicode.ToLower(r))
	}
	s := strings.ReplaceAll(string(kebab), ".", "-")
	mapped := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '.' {
			return r
		}
		return '-'
	}, s)
	for strings.Contains(mapped, "--") {
		mapped = strings.ReplaceAll(mapped, "--", "-")
	}
	return strings.Trim(mapped, "-")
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
