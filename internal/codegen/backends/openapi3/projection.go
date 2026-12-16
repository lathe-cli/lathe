package openapi3

import (
	"maps"
	"slices"
	"strings"

	"github.com/lathe-cli/lathe/internal/codegen/backends/document"
	"github.com/lathe-cli/lathe/internal/diagnostic"
	"github.com/lathe-cli/lathe/internal/sourceconfig"
)

var operationMethods = []string{"get", "post", "put", "delete", "patch", "head", "options", "trace"}

func parseDocument(root *document.Node, expose *sourceconfig.OpenAPIExpose, documents *schemaDocuments) (*oas3Doc, diagnostic.Collection, diagnostic.Collection) {
	var diags, deferred diagnostic.Collection
	if root.Null() || root.Fields() == nil {
		position := diagnostic.Position{}
		if root != nil {
			position = root.Position
		}
		diags.Add(position, "OpenAPI document requires an object")
		return nil, diags, nil
	}
	r := &referenceResolver{
		root: root, documents: documents,
		reachable: map[string]*document.Node{},
		names:     map[schemaTarget]string{},
	}
	fields := maps.Clone(root.Fields())
	paths := root.Get("paths")
	if !paths.Null() && paths.Fields() == nil {
		diags.Add(paths.Position, "paths requires an object")
	}
	projected := map[string]*document.Node{}
	for _, path := range slices.Sorted(maps.Keys(paths.Fields())) {
		item := paths.Get(path)
		if item.Null() {
			continue
		}
		resolved, pathDiags := r.resolve(item, "pathItems")
		selected := map[string]*document.Node{}
		for _, method := range operationMethods {
			op := resolved.Get(method)
			if !op.Null() && exposedNode(op, expose) {
				selected[method] = op
			}
		}
		if expose != nil && len(selected) == 0 {
			deferred = append(deferred, pathDiags...)
			continue
		}
		r.diags = append(r.diags, pathDiags...)
		if resolved.Fields() == nil || len(selected) == 0 {
			continue
		}
		itemFields := maps.Clone(resolved.Fields())
		for _, method := range operationMethods {
			delete(itemFields, method)
		}
		itemFields["parameters"] = r.parameters(resolved.Get("parameters"))
		for _, method := range operationMethods {
			op := selected[method]
			if op == nil {
				continue
			}
			if op.Fields() == nil {
				r.diags.Add(op.Position, "operation requires an object")
				continue
			}
			opFields := maps.Clone(op.Fields())
			opFields["parameters"] = r.parameters(op.Get("parameters"))
			if !op.Get("requestBody").Null() {
				body, bodyDiags := r.resolve(op.Get("requestBody"), "requestBodies")
				r.diags = append(r.diags, bodyDiags...)
				opFields["requestBody"] = body
				r.content(body)
			}
			responses := op.Get("responses")
			if responses.Fields() != nil {
				responseFields := maps.Clone(responses.Fields())
				for _, code := range slices.Sorted(maps.Keys(responseFields)) {
					response, responseDiags := r.resolve(responses.Get(code), "responses")
					r.diags = append(r.diags, responseDiags...)
					responseFields[code] = response
					r.content(response)
				}
				opFields["responses"] = responses.WithFields(responseFields)
			}
			itemFields[method] = op.WithFields(opFields)
		}
		projected[path] = resolved.WithFields(itemFields)
	}
	fields["paths"] = root.WithFields(projected)
	componentNode := root.Get("components")
	componentFields := maps.Clone(componentNode.Fields())
	if componentFields == nil {
		componentFields = map[string]*document.Node{}
	}
	delete(componentFields, "parameters")
	delete(componentFields, "requestBodies")
	delete(componentFields, "responses")
	delete(componentFields, "pathItems")
	delete(componentFields, "schemas")
	fields["components"] = root.WithFields(componentFields)
	var doc oas3Doc
	diags = append(diags, r.diags...)
	diags = append(diags, document.Decode(root.WithFields(fields), &doc)...)
	if doc.Components == nil {
		doc.Components = &components{}
	}
	doc.Components.Schemas = map[string]*schemaNode{}
	schemas := map[string]*document.Node{}
	maps.Copy(schemas, root.Get("components", "schemas").Fields())
	maps.Copy(schemas, r.reachable)
	for _, name := range slices.Sorted(maps.Keys(schemas)) {
		node := schemas[name]
		var schema *schemaNode
		errors := document.Decode(node, &schema)
		if r.reachable[name] != nil {
			diags = append(diags, errors...)
		}
		if len(errors) == 0 {
			doc.Components.Schemas[name] = schema
		}
	}
	for path, item := range doc.Paths {
		for _, pair := range item.operations() {
			if pair.op != nil {
				pair.op.position = projected[path].Get(strings.ToLower(pair.method)).Position
				pair.op.sourceSchemes = doc.Components.SecuritySchemes
			}
		}
	}
	return &doc, diags, deferred
}

func exposedNode(op *document.Node, expose *sourceconfig.OpenAPIExpose) bool {
	if expose == nil || slices.Contains(expose.OperationIDs, op.Get("operationId").Text()) {
		return true
	}
	for _, tag := range op.Get("tags").Items() {
		if slices.Contains(expose.Tags, tag.Text()) {
			return true
		}
	}
	return false
}
