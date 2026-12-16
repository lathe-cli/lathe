package render

import (
	"fmt"

	"github.com/lathe-cli/lathe/pkg/runtime"
)

func collectCommandSchemaDefs(specs []runtime.CommandSpec) ([]runtime.CommandSpec, map[string]*runtime.SchemaSpec) {
	merged := map[string]*runtime.SchemaSpec{}
	out := make([]runtime.CommandSpec, len(specs))
	for i, spec := range specs {
		out[i] = bindCommandSchemaDefs(spec, merged)
	}
	if len(merged) == 0 {
		return out, nil
	}
	return out, merged
}

func collectWorkflowSchemaDefs(specs []runtime.WorkflowSpec) ([]runtime.WorkflowSpec, map[string]*runtime.SchemaSpec) {
	merged := map[string]*runtime.SchemaSpec{}
	out := make([]runtime.WorkflowSpec, len(specs))
	for i, wf := range specs {
		copied := wf
		if len(wf.Steps) > 0 {
			steps := make([]runtime.WorkflowStepSpec, len(wf.Steps))
			for j, step := range wf.Steps {
				step.Operation = bindCommandSchemaDefs(step.Operation, merged)
				steps[j] = step
			}
			copied.Steps = steps
		}
		out[i] = copied
	}
	if len(merged) == 0 {
		return out, nil
	}
	return out, merged
}

func bindCommandSchemaDefs(spec runtime.CommandSpec, merged map[string]*runtime.SchemaSpec) runtime.CommandSpec {
	if spec.RequestBody == nil {
		return spec
	}
	body := *spec.RequestBody
	if body.RuntimeSchema != nil {
		rs := *body.RuntimeSchema
		rs.Operation = bindCommandSchemaDefs(rs.Operation, merged)
		body.RuntimeSchema = &rs
	}
	if body.Schema == nil || (len(body.Defs) == 0 && len(body.Schema.Defs) == 0) {
		body.Defs = nil
		spec.RequestBody = &body
		return spec
	}
	before := len(merged)
	body.Schema = runtime.MergeSchemaDefs(merged, body.Schema, body.Defs, func(name string, attempt int) string {
		return fmt.Sprintf("%s__wf_%d", name, attempt+1)
	})
	if len(merged) > before || body.Schema != nil && schemaReferencesDefs(body.Schema) {
		body.Defs = merged
	} else {
		body.Defs = nil
	}
	spec.RequestBody = &body
	return spec
}

func schemaReferencesDefs(node *runtime.SchemaSpec) bool {
	if node == nil {
		return false
	}
	if runtime.SchemaDefName(node.Ref) != "" {
		return true
	}
	for _, prop := range node.Properties {
		if schemaReferencesDefs(prop) {
			return true
		}
	}
	for _, prop := range node.PatternProperties {
		if schemaReferencesDefs(prop) {
			return true
		}
	}
	if schemaReferencesDefs(node.Not) || schemaReferencesDefs(node.Items) {
		return true
	}
	for _, b := range node.AnyOf {
		if schemaReferencesDefs(b) {
			return true
		}
	}
	for _, b := range node.OneOf {
		if schemaReferencesDefs(b) {
			return true
		}
	}
	for _, b := range node.AllOf {
		if schemaReferencesDefs(b) {
			return true
		}
	}
	if node.AdditionalProperties != nil && schemaReferencesDefs(node.AdditionalProperties.Schema) {
		return true
	}
	return false
}
