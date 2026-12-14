package openapi3

import (
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"

	"github.com/lathe-cli/lathe/internal/codegen/backends/document"
)

func (r *referenceResolver) schema(n *document.Node, chain map[string]bool) {
	if n.Null() {
		return
	}
	if n.Fields() == nil {
		r.diags.Add(n.Position, "schema requires an object")
		return
	}
	ref := n.Get("$ref")
	if !ref.Null() {
		name, err := referenceName(ref.Text(), "schemas")
		if err != nil {
			r.diags.Add(ref.Position, "%v", err)
		} else if chain[name] {
			r.diags.Add(ref.Position, "cyclic schema reference %q", ref.Text())
			return
		} else {
			target := r.root.Get("components", "schemas", name)
			if target.Null() || target.Fields() == nil {
				r.diags.Add(ref.Position, "schema reference %q has no valid object target", ref.Text())
			} else {
				if r.visited[n] {
					return
				}
				r.visited[n] = true
				r.reachable[name] = true
				next := maps.Clone(chain)
				next[name] = true
				r.schema(target, next)
			}
		}
	} else {
		if r.visited[n] {
			return
		}
		r.visited[n] = true
	}
	for _, name := range slices.Sorted(maps.Keys(n.Get("properties").Fields())) {
		r.schema(n.Get("properties", name), map[string]bool{})
	}
	r.schema(n.Get("items"), map[string]bool{})
	additional := n.Get("additionalProperties")
	if additional.Fields() != nil {
		r.schema(additional, map[string]bool{})
	}
	for _, key := range []string{"allOf", "anyOf", "oneOf"} {
		for _, child := range n.Get(key).Items() {
			r.schema(child, chain)
		}
	}
}

func schemaReference(name string) string {
	return oas3RefPrefix + url.PathEscape(strings.NewReplacer("~", "~0", "/", "~1").Replace(name))
}

func isolateDocumentSchemas(doc, prior *oas3Doc, index int) {
	if doc.Components == nil || prior.Components == nil {
		return
	}
	names := map[string]string{}
	used := map[string]bool{}
	for key := range prior.Components.Schemas {
		used[key] = true
	}
	for key := range doc.Components.Schemas {
		used[key] = true
	}
	for _, key := range slices.Sorted(maps.Keys(doc.Components.Schemas)) {
		if _, exists := prior.Components.Schemas[key]; !exists {
			continue
		}
		candidate := fmt.Sprintf("%s__document_%d", key, index+1)
		for suffix := 2; used[candidate]; suffix++ {
			candidate = fmt.Sprintf("%s__document_%d_%d", key, index+1, suffix)
		}
		names[key] = candidate
		used[candidate] = true
	}
	for old, next := range names {
		doc.Components.Schemas[next] = doc.Components.Schemas[old]
		delete(doc.Components.Schemas, old)
	}
	visit := func(s *schemaNode) {
		walkSchema(s, func(node *schemaNode) {
			if name, err := referenceName(node.Ref, "schemas"); err == nil {
				if next, ok := names[name]; ok {
					node.Ref = schemaReference(next)
				}
			}
		})
	}
	for _, schema := range doc.Components.Schemas {
		visit(schema)
	}
	for _, item := range doc.Paths {
		for i := range item.Parameters {
			visit(item.Parameters[i].Schema)
		}
		for _, pair := range item.operations() {
			if pair.op == nil {
				continue
			}
			for i := range pair.op.Parameters {
				visit(pair.op.Parameters[i].Schema)
			}
			if pair.op.RequestBody != nil {
				for _, media := range pair.op.RequestBody.Content {
					visit(media.Schema)
				}
			}
			for _, response := range pair.op.Responses {
				for _, media := range response.Content {
					visit(media.Schema)
				}
			}
		}
	}
}

func walkSchema(s *schemaNode, visit func(*schemaNode)) {
	if s == nil {
		return
	}
	visit(s)
	for _, child := range s.Properties {
		walkSchema(child, visit)
	}
	walkSchema(s.Items, visit)
	if s.AdditionalProperties != nil {
		walkSchema(s.AdditionalProperties.Schema, visit)
	}
	for _, children := range [][]*schemaNode{s.AllOf, s.AnyOf, s.OneOf} {
		for _, child := range children {
			walkSchema(child, visit)
		}
	}
}
