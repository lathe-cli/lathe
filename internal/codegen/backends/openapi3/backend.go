package openapi3

import (
	"cmp"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/lathe-cli/lathe/internal/codegen/backends/document"
	"github.com/lathe-cli/lathe/internal/codegen/rawir"
	"github.com/lathe-cli/lathe/internal/diagnostic"
	"github.com/lathe-cli/lathe/internal/sourceconfig"
)

func Parse(src *sourceconfig.Source, syncDir string) (*rawir.RawModule, error) {
	all := &oas3Doc{}
	paths := map[operationPath]map[string]*operation{}
	allowedOperationIDs := map[string]bool{}
	matchedOperationIDs := map[string]int{}
	matchedTags := map[string]bool{}
	if src.OpenAPI3.Expose != nil {
		for _, operationID := range src.OpenAPI3.Expose.OperationIDs {
			allowedOperationIDs[operationID] = true
		}
	}
	documents := newSchemaDocuments(syncDir, src.OpenAPI3.SchemaRefs)
	var diags, deferred diagnostic.Collection
	for index, rel := range src.OpenAPI3.Files {
		p := filepath.Join(syncDir, rel)
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", p, err)
		}
		root, readDiags := document.Read(p, data)
		diags = append(diags, readDiags...)
		if len(readDiags) != 0 {
			continue
		}
		doc, parseDiags, skipped := parseDocument(root, src.OpenAPI3.Expose, documents)
		diags = append(diags, parseDiags...)
		deferred = append(deferred, skipped...)
		if len(parseDiags) != 0 {
			continue
		}
		materializeParameterSchemas(doc)
		isolateDocumentSchemas(doc, all, index)
		applyServerBasePaths(doc, src.Name, p, src.BasePath)
		applyEffectiveSecurity(doc)
		selectExposedOperations(doc, src.OpenAPI3.Expose, allowedOperationIDs, matchedOperationIDs, matchedTags)
		diags = append(diags, mergeDoc(all, doc, paths, src.Name, p)...)
	}
	if len(diags) != 0 {
		return nil, diags
	}
	mod := toRawIR(src.Name, all, paths)
	if src.OpenAPI3.Expose == nil {
		return mod, nil
	}
	filtered, err := filterExposedOperations(src.Name, mod, src.OpenAPI3.Expose, matchedOperationIDs, matchedTags)
	if err != nil && len(deferred) != 0 {
		return nil, fmt.Errorf("%w\n%v", err, deferred)
	}
	return filtered, err
}

func selectExposedOperations(doc *oas3Doc, expose *sourceconfig.OpenAPIExpose, allowed map[string]bool, matched map[string]int, matchedTags map[string]bool) {
	for _, item := range doc.Paths {
		for _, pair := range item.operations() {
			op := pair.op
			if op == nil {
				continue
			}
			op.exposed = expose == nil || allowed[op.OperationID]
			if allowed[op.OperationID] {
				matched[op.OperationID]++
			}
			if expose != nil {
				for _, tag := range expose.Tags {
					if slices.Contains(op.Tags, tag) {
						op.exposed = true
						matchedTags[tag] = true
					}
				}
			}
		}
	}
}

func filterExposedOperations(source string, mod *rawir.RawModule, expose *sourceconfig.OpenAPIExpose, matched map[string]int, matchedTags map[string]bool) (*rawir.RawModule, error) {
	generated := map[string]bool{}
	for _, op := range mod.Operations {
		generated[op.OperationID] = true
	}
	for _, operationID := range expose.OperationIDs {
		if matched[operationID] == 0 {
			return nil, fmt.Errorf("openapi3.expose.operation_ids entry %q matched no operations in source %q", operationID, source)
		}
		if matched[operationID] > 1 {
			return nil, fmt.Errorf("openapi3.expose.operation_ids entry %q is ambiguous in source %q: matched %d operations", operationID, source, matched[operationID])
		}
		if !generated[operationID] {
			return nil, fmt.Errorf("openapi3.expose.operation_ids entry %q was discarded while merging source %q", operationID, source)
		}
	}
	for _, tag := range expose.Tags {
		if !matchedTags[tag] {
			return nil, fmt.Errorf("openapi3.expose.tags entry %q matched no operations in source %q", tag, source)
		}
	}
	return mod, nil
}

func toRawIR(name string, doc *oas3Doc, paths map[operationPath]map[string]*operation) *rawir.RawModule {
	mod := &rawir.RawModule{
		Name:    name,
		Schemas: map[string]*rawir.RawSchema{},
	}
	if doc.Components != nil {
		for k, v := range doc.Components.Schemas {
			mod.Schemas[k] = convertSchema(v)
		}
	}
	mod.GroupDescriptions = make(map[string]string, len(doc.Tags))
	for _, tag := range doc.Tags {
		mod.GroupDescriptions[tag.Name] = tag.Description
	}
	keys := slices.SortedFunc(maps.Keys(paths), func(a, b operationPath) int {
		return cmp.Or(cmp.Compare(a.path, b.path), cmp.Compare(a.basePath, b.basePath))
	})
	for _, path := range keys {
		for _, method := range slices.Sorted(maps.Keys(paths[path])) {
			op := paths[path][method]
			if op == nil || !op.exposed {
				continue
			}
			mod.Operations = append(mod.Operations, convertOp(op, method, path.path, op.pathParams, doc.Security, op.sourceSchemes))
		}
	}
	return mod
}

func convertOp(op *operation, method, path string, pathParams []parameter, globalSecurity []map[string][]string, schemes map[string]document.SecurityScheme) rawir.RawOperation {
	out := rawir.RawOperation{
		OperationID:    op.OperationID,
		Summary:        op.Summary,
		Description:    op.Description,
		Method:         method,
		Path:           path,
		ServerBasePath: op.serverBasePath,
		Responses:      map[string]*rawir.RawResponse{},
	}
	if len(op.Tags) > 0 && op.Tags[0] != "" {
		out.Group = op.Tags[0]
	}

	seen := map[string]bool{}
	for _, p := range op.Parameters {
		seen[p.In+"\x00"+p.Name] = true
		out.Parameters = append(out.Parameters, convertParam(p))
	}
	for _, p := range pathParams {
		if seen[p.In+"\x00"+p.Name] {
			continue
		}
		out.Parameters = append(out.Parameters, convertParam(p))
	}

	if op.RequestBody != nil {
		mediaType, schema := contentSchema(op.RequestBody.Content, true)
		body := &rawir.RawRequestBody{Required: op.RequestBody.Required, MediaType: mediaType, Schema: schema}
		if media, ok := op.RequestBody.Content[mediaType]; ok {
			for name, enc := range media.Encoding {
				if strings.TrimSpace(enc.ContentType) == "" {
					continue
				}
				if body.PartContentTypes == nil {
					body.PartContentTypes = map[string]string{}
				}
				body.PartContentTypes[name] = enc.ContentType
			}
		}
		out.RequestBody = body
	}
	for code, resp := range op.Responses {
		mediaType, schema := contentSchema(resp.Content, false)
		out.Responses[code] = &rawir.RawResponse{MediaType: mediaType, Schema: schema}
	}
	if r, ok := out.Responses["200"]; ok && r.MediaType != "" {
		out.Produces = []string{r.MediaType}
	}
	sec := globalSecurity
	if op.Security != nil {
		sec = *op.Security
	}
	out.Security = document.Security(sec, schemes)
	return out
}

func convertParam(p parameter) rawir.RawParameter {
	typ := "string"
	var format, def, description string
	if p.Description != nil {
		description = *p.Description
	}
	var enum []string
	if p.Schema != nil {
		if p.Schema.Type.Value != "" {
			typ = p.Schema.Type.Value
		}
		format = p.Schema.Format
		def = document.String(p.Schema.Default)
		enum = document.Strings(p.Schema.Enum)
	}
	var explode *bool
	if p.Explode != nil {
		value := *p.Explode
		explode = &value
	}
	return rawir.RawParameter{
		Name:          p.Name,
		In:            p.In,
		Required:      p.Required,
		Type:          typ,
		Description:   description,
		Default:       def,
		Enum:          enum,
		Format:        format,
		Deprecated:    p.Deprecated,
		Style:         p.Style,
		Explode:       explode,
		AllowReserved: p.AllowReserved,
	}
}

func contentSchema(content map[string]mediaType, includeEmpty bool) (string, *rawir.RawSchema) {
	if media, ok := content["application/json"]; ok {
		return "application/json", convertSchema(media.Schema)
	}
	for _, name := range slices.Sorted(maps.Keys(content)) {
		if name != "" || includeEmpty {
			return name, convertSchema(content[name].Schema)
		}
	}
	return "", nil
}
