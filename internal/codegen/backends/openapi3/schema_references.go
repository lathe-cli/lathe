package openapi3

import (
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/lathe-cli/lathe/internal/codegen/backends/document"
)

func (r *referenceResolver) schema(n *document.Node, file string, aliases map[string]bool) *document.Node {
	if n.Null() {
		return n
	}
	if n.Fields() == nil {
		r.diags.Add(n.Position, "schema requires an object")
		return n
	}
	if file != "" && n != r.documents.roots[file] && (n.Get("id") != nil || n.Get("$id") != nil) {
		r.diags.Add(n.Position, "mapped schemas cannot change the base URI with a nested id or $id")
	}
	fields := maps.Clone(n.Fields())
	if ref := n.Get("$ref"); ref != nil {
		value, ok := ref.Value.(string)
		if !ok {
			r.diags.Add(ref.Position, "schema reference must be a string")
		} else if name, target, origin, err := r.schemaTarget(value, file); err != nil {
			r.diags.Add(ref.Position, "%v", err)
		} else if aliases[name] {
			r.diags.Add(ref.Position, "cyclic schema reference")
		} else {
			fields["$ref"] = &document.Node{Position: ref.Position, Value: schemaReference(name)}
			if r.reachable[name] == nil {
				r.reachable[name] = target
				if aliases == nil {
					aliases = map[string]bool{}
				}
				aliases[name] = true
				r.reachable[name] = r.schema(target, origin, aliases)
			}
		}
	}
	for _, key := range []string{"properties", "patternProperties"} {
		if children := n.Get(key); children.Fields() != nil {
			props := maps.Clone(children.Fields())
			for _, name := range slices.Sorted(maps.Keys(props)) {
				if key == "patternProperties" {
					if _, err := regexp.Compile(name); err != nil {
						r.diags.Add(children.Position, "patternProperties requires valid Go regular expressions")
					}
				}
				props[name] = r.schema(props[name], file, nil)
			}
			fields[key] = children.WithFields(props)
		}
	}
	for _, key := range []string{"items", "not", "additionalProperties"} {
		if child := n.Get(key); child != nil && (key != "additionalProperties" || child.Fields() != nil) {
			fields[key] = r.schema(child, file, nil)
		}
	}
	for _, key := range []string{"allOf", "anyOf", "oneOf"} {
		if children := n.Get(key); children.Items() != nil {
			items := slices.Clone(children.Items())
			for i, child := range items {
				items[i] = r.schema(child, file, nil)
			}
			fields[key] = &document.Node{Position: children.Position, Value: items}
		}
	}
	return n.WithFields(fields)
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
	for _, child := range s.PatternProperties {
		walkSchema(child, visit)
	}
	walkSchema(s.Not, visit)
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
