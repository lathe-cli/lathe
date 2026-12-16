package normalize

import (
	"strings"

	"github.com/lathe-cli/lathe/internal/codegen/rawir"
	"github.com/lathe-cli/lathe/pkg/runtime"
)

func responseComposition(s *rawir.RawSchema) *rawir.RawSchema {
	if s == nil || len(s.ResponseAllOf) == 0 {
		return s
	}
	response := *s
	response.AllOf = s.ResponseAllOf
	return &response
}

type schemaGraphBuilder struct {
	rawDefs map[string]*rawir.RawSchema
	defs    map[string]*runtime.SchemaSpec
	started map[string]bool
	request bool
}

func newSchemaGraphBuilder(rawDefs map[string]*rawir.RawSchema, request bool) *schemaGraphBuilder {
	return &schemaGraphBuilder{
		rawDefs: rawDefs,
		defs:    map[string]*runtime.SchemaSpec{},
		started: map[string]bool{},
		request: request,
	}
}

func (b *schemaGraphBuilder) compile(s *rawir.RawSchema) *runtime.SchemaSpec {
	if s == nil {
		return nil
	}
	if !b.request {
		s = responseComposition(s)
	}
	if s.Ref != "" {
		if name, ok := strings.CutPrefix(s.Ref, rawir.RefPrefix); ok && b.rawDefs[name] != nil {
			if !b.started[name] {
				b.started[name] = true
				b.defs[name] = b.compileNode(b.rawDefs[name])
			}
			refSpec := &runtime.SchemaSpec{Ref: runtime.SchemaDefRef(name)}
			if rawSchemaHasRefSiblings(s) {
				sibling := *s
				sibling.Ref = ""
				combined := &runtime.SchemaSpec{AllOf: []*runtime.SchemaSpec{refSpec, b.compileNode(&sibling)}}
				if b.request && hasAnyRequired(combined) {
					readOnly := map[string]bool{}
					collectReadOnlyProperties(s, b.rawDefs, map[string]bool{}, readOnly)
					removeReadOnlyRequired(combined, readOnly)
				}
				return combined
			}
			refSpec.Nullable = s.Nullable
			refSpec.Description = s.Description
			return refSpec
		}
	}
	return b.compileNode(s)
}

func (b *schemaGraphBuilder) compileNode(s *rawir.RawSchema) *runtime.SchemaSpec {
	if s == nil {
		return nil
	}
	if !b.request {
		s = responseComposition(s)
	}
	if s.Ref != "" {
		if name, ok := strings.CutPrefix(s.Ref, rawir.RefPrefix); ok && b.rawDefs[name] != nil {
			return b.compile(s)
		}
	}
	out := &runtime.SchemaSpec{
		Ref:         s.Ref,
		Type:        s.Type,
		Description: s.Description,
		Format:      s.Format,
		Nullable:    s.Nullable,
		Enum:        append([]string(nil), s.Enum...),
	}
	if len(s.Properties) > 0 {
		out.Properties = make(map[string]*runtime.SchemaSpec, len(s.Properties))
		for k, v := range s.Properties {
			out.Properties[k] = b.compile(v)
		}
	}
	if len(s.PatternProperties) > 0 {
		out.PatternProperties = make(map[string]*runtime.SchemaSpec, len(s.PatternProperties))
		for pattern, child := range s.PatternProperties {
			out.PatternProperties[pattern] = b.compile(child)
		}
	}
	out.Not = b.compile(s.Not)
	out.Required = append([]string(nil), s.Required...)
	out.Items = b.compile(s.Items)
	out.AnyOf = b.compileSlice(s.AnyOf)
	out.OneOf = b.compileSlice(s.OneOf)
	out.AllOf = b.compileSlice(s.AllOf)
	if s.AdditionalProperties != nil {
		out.AdditionalProperties = &runtime.AdditionalPropertiesSpec{
			Allowed: s.AdditionalProperties.Allowed,
			Schema:  b.compile(s.AdditionalProperties.Schema),
		}
	}
	if b.request && hasAnyRequired(out) {
		readOnly := map[string]bool{}
		collectReadOnlyProperties(s, b.rawDefs, map[string]bool{}, readOnly)
		removeReadOnlyRequired(out, readOnly)
	}
	return out
}

func (b *schemaGraphBuilder) compileSlice(schemas []*rawir.RawSchema) []*runtime.SchemaSpec {
	if len(schemas) == 0 {
		return nil
	}
	out := make([]*runtime.SchemaSpec, len(schemas))
	for i, schema := range schemas {
		out[i] = b.compile(schema)
	}
	return out
}

func schemaUsesDefs(s *runtime.SchemaSpec) bool {
	if s == nil {
		return false
	}
	if runtime.SchemaDefName(s.Ref) != "" {
		return true
	}
	for _, prop := range s.Properties {
		if schemaUsesDefs(prop) {
			return true
		}
	}
	for _, prop := range s.PatternProperties {
		if schemaUsesDefs(prop) {
			return true
		}
	}
	if schemaUsesDefs(s.Not) || schemaUsesDefs(s.Items) {
		return true
	}
	for _, child := range s.AnyOf {
		if schemaUsesDefs(child) {
			return true
		}
	}
	for _, child := range s.OneOf {
		if schemaUsesDefs(child) {
			return true
		}
	}
	for _, child := range s.AllOf {
		if schemaUsesDefs(child) {
			return true
		}
	}
	if s.AdditionalProperties != nil && schemaUsesDefs(s.AdditionalProperties.Schema) {
		return true
	}
	return false
}

func hasAnyRequired(s *runtime.SchemaSpec) bool {
	if s == nil {
		return false
	}
	if len(s.Required) > 0 {
		return true
	}
	for _, child := range s.AllOf {
		if hasAnyRequired(child) {
			return true
		}
	}
	return false
}

func rawSchemaHasRefSiblings(s *rawir.RawSchema) bool {
	return s.Type != "" || s.Format != "" || len(s.Enum) > 0 || len(s.Properties) > 0 || len(s.PatternProperties) > 0 || s.Not != nil || len(s.Required) > 0 || s.Items != nil || len(s.AnyOf) > 0 || len(s.OneOf) > 0 || len(s.AllOf) > 0 || s.AdditionalProperties != nil
}

func collectReadOnlyProperties(s *rawir.RawSchema, defs map[string]*rawir.RawSchema, visited map[string]bool, names map[string]bool) {
	if s == nil {
		return
	}
	if s.Ref != "" && !visited[s.Ref] {
		visited[s.Ref] = true
		collectReadOnlyProperties(rawir.Resolve(s, defs), defs, visited, names)
	}
	for name, property := range s.Properties {
		if schemaReadOnly(property, defs, map[string]bool{}) {
			names[name] = true
		}
	}
	for _, child := range s.AllOf {
		collectReadOnlyProperties(child, defs, visited, names)
	}
}

func schemaReadOnly(s *rawir.RawSchema, defs map[string]*rawir.RawSchema, visited map[string]bool) bool {
	if s == nil {
		return false
	}
	if s.ReadOnly {
		return true
	}
	if s.Ref != "" && !visited[s.Ref] {
		visited[s.Ref] = true
		if schemaReadOnly(rawir.Resolve(s, defs), defs, visited) {
			return true
		}
	}
	for _, child := range s.AllOf {
		if schemaReadOnly(child, defs, visited) {
			return true
		}
	}
	return false
}

func removeReadOnlyRequired(s *runtime.SchemaSpec, names map[string]bool) {
	if s == nil {
		return
	}
	if len(s.Required) > 0 {
		kept := s.Required[:0]
		for _, name := range s.Required {
			if !names[name] {
				kept = append(kept, name)
			}
		}
		if len(kept) == 0 {
			s.Required = nil
		} else {
			s.Required = kept
		}
	}
	for _, child := range s.AllOf {
		removeReadOnlyRequired(child, names)
	}
}
