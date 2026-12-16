package render

import (
	"fmt"
	"maps"
	"reflect"
	"slices"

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
	reachable := collectReachableRenderDefs(body.Schema, body.Defs)
	if len(reachable) == 0 {
		body.Defs = nil
		spec.RequestBody = &body
		return spec
	}
	rename := map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(reachable)) {
		def := reachable[name]
		if existing, ok := merged[name]; ok && !reflect.DeepEqual(existing, def) {
			candidate := name + "__wf_2"
			for n := 2; merged[candidate] != nil && !reflect.DeepEqual(merged[candidate], def); n++ {
				candidate = fmt.Sprintf("%s__wf_%d", name, n)
			}
			rename[name] = candidate
		}
	}
	for _, name := range slices.Sorted(maps.Keys(reachable)) {
		targetName := name
		if renamed, ok := rename[name]; ok {
			targetName = renamed
		}
		def := reachable[name]
		if len(rename) > 0 {
			def = rewriteRenderSchemaRefs(def, rename)
		}
		merged[targetName] = def
	}
	if len(rename) > 0 {
		body.Schema = rewriteRenderSchemaRefs(body.Schema, rename)
	}
	body.Defs = merged
	spec.RequestBody = &body
	return spec
}

func collectReachableRenderDefs(root *runtime.SchemaSpec, defs map[string]*runtime.SchemaSpec) map[string]*runtime.SchemaSpec {
	if root == nil || len(defs) == 0 {
		return nil
	}
	out := map[string]*runtime.SchemaSpec{}
	visited := map[*runtime.SchemaSpec]bool{}
	var walk func(*runtime.SchemaSpec)
	walk = func(node *runtime.SchemaSpec) {
		if node == nil || visited[node] {
			return
		}
		visited[node] = true
		if node.Ref != "" {
			if name := runtime.SchemaDefName(node.Ref); name != "" {
				if target := defs[name]; target != nil {
					if _, exists := out[name]; !exists {
						out[name] = target
						walk(target)
					}
				}
			}
		}
		for _, name := range slices.Sorted(maps.Keys(node.Properties)) {
			walk(node.Properties[name])
		}
		walk(node.Items)
		for _, branch := range node.AnyOf {
			walk(branch)
		}
		for _, branch := range node.OneOf {
			walk(branch)
		}
		for _, branch := range node.AllOf {
			walk(branch)
		}
		if node.AdditionalProperties != nil {
			walk(node.AdditionalProperties.Schema)
		}
	}
	walk(root)
	return out
}

func rewriteRenderSchemaRefs(node *runtime.SchemaSpec, rename map[string]string) *runtime.SchemaSpec {
	if node == nil || len(rename) == 0 {
		return node
	}
	copied := *node
	if copied.Ref != "" {
		if name := runtime.SchemaDefName(copied.Ref); name != "" {
			if next, ok := rename[name]; ok {
				copied.Ref = runtime.SchemaDefRef(next)
			}
		}
	}
	if len(copied.Properties) > 0 {
		props := make(map[string]*runtime.SchemaSpec, len(copied.Properties))
		for k, v := range copied.Properties {
			props[k] = rewriteRenderSchemaRefs(v, rename)
		}
		copied.Properties = props
	}
	if copied.Items != nil {
		copied.Items = rewriteRenderSchemaRefs(copied.Items, rename)
	}
	if len(copied.AnyOf) > 0 {
		out := make([]*runtime.SchemaSpec, len(copied.AnyOf))
		for i, v := range copied.AnyOf {
			out[i] = rewriteRenderSchemaRefs(v, rename)
		}
		copied.AnyOf = out
	}
	if len(copied.OneOf) > 0 {
		out := make([]*runtime.SchemaSpec, len(copied.OneOf))
		for i, v := range copied.OneOf {
			out[i] = rewriteRenderSchemaRefs(v, rename)
		}
		copied.OneOf = out
	}
	if len(copied.AllOf) > 0 {
		out := make([]*runtime.SchemaSpec, len(copied.AllOf))
		for i, v := range copied.AllOf {
			out[i] = rewriteRenderSchemaRefs(v, rename)
		}
		copied.AllOf = out
	}
	if copied.AdditionalProperties != nil {
		ap := *copied.AdditionalProperties
		ap.Schema = rewriteRenderSchemaRefs(ap.Schema, rename)
		copied.AdditionalProperties = &ap
	}
	return &copied
}
