package runtime

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/lathe-cli/lathe/internal/mediatype"
)

func applyPreset(target *CommandSpec, raw json.RawMessage) error {
	if target.RequestBody == nil || target.RequestBody.Template != "" || !mediatype.SupportsJSONBody(target.RequestBody.MediaType) || hasFormDataParams(target.Params) {
		return fmt.Errorf("shortcut body requires a JSON request body without a template")
	}
	decoded, err := decodeNumberPreserving(raw)
	fields, ok := decoded.(map[string]any)
	if err != nil || !ok || len(fields) == 0 {
		return fmt.Errorf("shortcut body must be a nonempty JSON object")
	}
	body := *target.RequestBody
	body.Preset = raw
	body.Required = false
	origSchema := body.Schema
	if schema := resolveSchema(body.Schema, body.Defs); schema != nil {
		if len(schema.AnyOf)+len(schema.OneOf)+len(schema.AllOf) > 0 || schema.Type != "" && schema.Type != "object" {
			return fmt.Errorf("shortcut body requires an object schema without top-level composition")
		}
		if err := validatePresetFields(schema, body.Defs, fields); err != nil {
			return err
		}
		partial := *schema
		partial.Required = nil
		body.Schema = &partial
		target.RequestBody = &body
		if err := validateStaticBodySchema(*target, []byte(raw)); err != nil {
			return fmt.Errorf("invalid shortcut body: %w", err)
		}
		body.Schema = origSchema
		for _, key := range schema.Required {
			if _, fixed := fields[key]; !fixed {
				body.Required = true
			}
		}
	}
	if sensitivePreset(body.Schema, body.Defs, fields, nil) {
		return fmt.Errorf("shortcut body requires nonempty, non-sensitive field names")
	}
	target.Params = slices.DeleteFunc(target.Params, func(p ParamSpec) bool {
		name := p.Name
		if p.NestedBody {
			name, _, _ = strings.Cut(name, ".")
		}
		_, fixed := fields[name]
		return p.In == InBody && fixed
	})
	resolvedRoot := resolveSchema(body.Schema, body.Defs)
	body.SetOnlyFields = slices.DeleteFunc(slices.Clone(body.SetOnlyFields), func(key string) bool {
		root := key
		if resolvedRoot != nil && resolvedRoot.Properties[key] == nil {
			root, _, _ = strings.Cut(key, ".")
		}
		_, fixed := fields[root]
		return fixed
	})
	target.RequestBody = &body
	return nil
}

func sensitivePreset(schema *SchemaSpec, defs map[string]*SchemaSpec, value any, path []pathSegment) bool {
	switch v := value.(type) {
	case map[string]any:
		for key, item := range v {
			next := append(path, pathSegment{key: key, idx: -1})
			if strings.TrimSpace(key) == "" || isSensitiveStringParam(ParamSpec{Name: key, GoType: "string"}) || sensitiveSchemaPathWithDefs(schema, defs, next) || sensitivePreset(schema, defs, item, next) {
				return true
			}
		}
	case []any:
		var next []pathSegment
		if len(path) == 0 || path[len(path)-1].idx >= 0 {
			next = append(path[:len(path):len(path)], pathSegment{key: "", idx: 0})
		} else {
			next = append([]pathSegment(nil), path...)
			next[len(next)-1].idx = 0
		}
		if sensitiveSchemaPathWithDefs(schema, defs, next) {
			return true
		}
		for _, item := range v {
			if sensitivePreset(schema, defs, item, next) {
				return true
			}
		}
	}
	return false
}

func validatePresetFields(schema *SchemaSpec, defs map[string]*SchemaSpec, value any) error {
	schema = resolveSchema(schema, defs)
	if schema == nil || value == nil {
		return nil
	}
	if len(schema.Enum) > 0 && !slices.Contains(schema.Enum, fmt.Sprint(value)) {
		return fmt.Errorf("shortcut field is outside the allowed enum")
	}
	switch v := value.(type) {
	case map[string]any:
		for key, item := range v {
			child := schema.Properties[key]
			if child == nil {
				extra := schema.AdditionalProperties
				if extra == nil && len(schema.Properties) > 0 || extra != nil && !extra.Allowed && extra.Schema == nil {
					return fmt.Errorf("unknown shortcut body field %q", key)
				}
				if extra != nil {
					child = extra.Schema
				}
			}
			if err := validatePresetFields(child, defs, item); err != nil {
				return fmt.Errorf("field %q: %w", key, err)
			}
		}
	case []any:
		for _, item := range v {
			if err := validatePresetFields(schema.Items, defs, item); err != nil {
				return err
			}
		}
	}
	return nil
}
