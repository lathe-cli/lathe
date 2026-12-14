package swagger

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/lathe-cli/lathe/internal/codegen/backends/document"
	"github.com/lathe-cli/lathe/internal/codegen/rawir"
	"github.com/lathe-cli/lathe/internal/sourceconfig"
	"gopkg.in/yaml.v3"
)

type swaggerDoc struct {
	Tags                []document.Tag                     `json:"tags"`
	Produces            []string                           `json:"produces"`
	Definitions         map[string]*schemaNode             `json:"definitions"`
	SecurityDefinitions map[string]document.SecurityScheme `json:"securityDefinitions"`
	Paths               map[string]*pathItem               `json:"paths"`
	Security            []map[string][]string              `json:"security"`
	BasePath            string                             `json:"basePath"`
}

type pathItem struct {
	Parameters []parameter `json:"parameters"`
	Get        *operation  `json:"get"`
	Post       *operation  `json:"post"`
	Put        *operation  `json:"put"`
	Delete     *operation  `json:"delete"`
	Patch      *operation  `json:"patch"`
	Head       *operation  `json:"head"`
	Options    *operation  `json:"options"`
}

func (p *pathItem) operations() map[string]*operation {
	if p == nil {
		return nil
	}
	return map[string]*operation{"get": p.Get, "post": p.Post, "put": p.Put, "delete": p.Delete, "patch": p.Patch, "head": p.Head, "options": p.Options}
}

type operationPath struct {
	path     string
	basePath string
}

type operation struct {
	OperationID string                 `json:"operationId"`
	Tags        []string               `json:"tags"`
	Parameters  []parameter            `json:"parameters"`
	Summary     string                 `json:"summary"`
	Description string                 `json:"description"`
	Responses   map[string]response    `json:"responses"`
	Produces    []string               `json:"produces"`
	Security    *[]map[string][]string `json:"security"`
}

type parameter struct {
	Name             string      `json:"name"`
	In               string      `json:"in"`
	Required         bool        `json:"required"`
	Type             string      `json:"type"`
	Format           string      `json:"format,omitempty"`
	Description      string      `json:"description"`
	Schema           *schemaNode `json:"schema,omitempty"`
	Default          any         `json:"default,omitempty"`
	Enum             []any       `json:"enum,omitempty"`
	Deprecated       bool        `json:"x-deprecated,omitempty"`
	CollectionFormat string      `json:"collectionFormat"`
}

type response struct {
	Schema *schemaNode `json:"schema,omitempty"`
}

type schemaNode struct {
	Ref                  string                      `json:"$ref,omitempty"`
	Type                 string                      `json:"type,omitempty"`
	Description          string                      `json:"description,omitempty"`
	Format               string                      `json:"format,omitempty"`
	Enum                 []any                       `json:"enum,omitempty"`
	Nullable             bool                        `json:"x-nullable,omitempty"`
	ReadOnly             bool                        `json:"readOnly,omitempty"`
	Properties           map[string]*schemaNode      `json:"properties,omitempty"`
	Required             []string                    `json:"required,omitempty"`
	Items                *schemaNode                 `json:"items,omitempty"`
	AllOf                []*schemaNode               `json:"allOf,omitempty"`
	AdditionalProperties *schemaAdditionalProperties `json:"additionalProperties,omitempty"`
}

type schemaAdditionalProperties struct {
	Allowed bool
	Schema  *schemaNode
}

func (p *schemaAdditionalProperties) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if bytes.Equal(data, []byte("true")) || bytes.Equal(data, []byte("false")) {
		p.Schema = nil
		return json.Unmarshal(data, &p.Allowed)
	}
	if len(data) == 0 || data[0] != '{' {
		return fmt.Errorf("additionalProperties must be a boolean or schema")
	}
	var schema schemaNode
	if err := json.Unmarshal(data, &schema); err != nil {
		return err
	}
	p.Allowed = false
	p.Schema = &schema
	return nil
}

func Parse(src *sourceconfig.Source, syncDir string) (*rawir.RawModule, error) {
	all := &swaggerDoc{
		Definitions:         map[string]*schemaNode{},
		SecurityDefinitions: map[string]document.SecurityScheme{},
	}
	paths := map[operationPath]map[string]operation{}
	for _, rel := range src.Swagger.Files {
		p := filepath.Join(syncDir, rel)
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", p, err)
		}
		if ext := strings.ToLower(filepath.Ext(p)); ext == ".yaml" || ext == ".yml" {
			var document any
			if err := yaml.Unmarshal(data, &document); err != nil {
				return nil, fmt.Errorf("parse %s: %w", p, err)
			}
			data, err = json.Marshal(document)
			if err != nil {
				return nil, fmt.Errorf("parse %s: %w", p, err)
			}
		}
		var sw swaggerDoc
		if err := json.Unmarshal(data, &sw); err != nil {
			return nil, fmt.Errorf("parse %s: %w", p, err)
		}
		if src.BasePath != nil {
			sw.BasePath = *src.BasePath
		}
		applyEffectiveSecurity(&sw)
		mergeDoc(all, paths, &sw, src.Name, p)
	}
	return toRawIR(src.Name, all, paths), nil
}

func applyEffectiveSecurity(doc *swaggerDoc) {
	if doc.Security == nil {
		return
	}
	security := doc.Security
	for _, item := range doc.Paths {
		for _, op := range item.operations() {
			if op != nil && op.Security == nil {
				op.Security = &security
			}
		}
	}
}

func mergeDoc(dst *swaggerDoc, paths map[operationPath]map[string]operation, add *swaggerDoc, module, origin string) {
	basePath, err := document.ServerBasePath(strings.TrimSpace(add.BasePath))
	if err != nil {
		fmt.Fprintf(os.Stderr, "warn: %s: unsupported basePath %q in %s (ignored)\n", module, add.BasePath, origin)
	}
	dst.Tags = document.MergeTags(dst.Tags, add.Tags, module, origin)
	document.MergeNamed(dst.Definitions, add.Definitions, "definition", module, origin)
	document.MergeNamed(dst.SecurityDefinitions, add.SecurityDefinitions, "security scheme", module, origin)
	for _, path := range slices.Sorted(maps.Keys(add.Paths)) {
		item := add.Paths[path]
		if item == nil {
			continue
		}
		methods := item.operations()
		key := operationPath{path: path, basePath: basePath}
		bucket, ok := paths[key]
		if !ok {
			bucket = map[string]operation{}
			paths[key] = bucket
		}
		for _, m := range slices.Sorted(maps.Keys(methods)) {
			raw := methods[m]
			if raw == nil {
				continue
			}
			op := *raw
			inherited := make([]parameter, 0, len(item.Parameters))
			seen := map[string]bool{}
			for _, p := range op.Parameters {
				seen[p.In+"\x00"+p.Name] = true
			}
			for _, p := range item.Parameters {
				if !seen[p.In+"\x00"+p.Name] {
					inherited = append(inherited, p)
				}
			}
			op.Parameters = append(append([]parameter(nil), op.Parameters...), inherited...)
			if _, exists := bucket[m]; exists {
				fmt.Fprintf(os.Stderr, "warn: %s: duplicate %s %s in %s (kept first)\n", module, strings.ToUpper(m), path, origin)
				continue
			}
			bucket[m] = op
		}
	}
}

func toRawIR(name string, doc *swaggerDoc, paths map[operationPath]map[string]operation) *rawir.RawModule {
	mod := &rawir.RawModule{
		Name:    name,
		Schemas: make(map[string]*rawir.RawSchema, len(doc.Definitions)),
	}
	for k, v := range doc.Definitions {
		mod.Schemas[k] = convertSchema(v)
	}
	mod.GroupDescriptions = make(map[string]string, len(doc.Tags))
	for _, tag := range doc.Tags {
		mod.GroupDescriptions[tag.Name] = tag.Description
	}
	for _, path := range slices.SortedFunc(maps.Keys(paths), func(a, b operationPath) int {
		return cmp.Or(cmp.Compare(a.path, b.path), cmp.Compare(a.basePath, b.basePath))
	}) {
		methods := paths[path]
		for _, m := range []string{"get", "post", "put", "delete", "patch", "head", "options"} {
			op, ok := methods[m]
			if !ok {
				continue
			}
			mod.Operations = append(mod.Operations, convertOp(op, m, path, doc.Produces, doc.Security, doc.SecurityDefinitions))
		}
	}
	return mod
}

func convertOp(op operation, method string, path operationPath, docProduces []string, globalSecurity []map[string][]string, schemes map[string]document.SecurityScheme) rawir.RawOperation {
	out := rawir.RawOperation{
		OperationID:    op.OperationID,
		Summary:        op.Summary,
		Description:    op.Description,
		Method:         strings.ToUpper(method),
		Path:           path.path,
		ServerBasePath: path.basePath,
		Responses:      map[string]*rawir.RawResponse{},
	}
	if len(op.Tags) > 0 && op.Tags[0] != "" {
		out.Group = op.Tags[0]
	}
	produces := op.Produces
	if len(produces) == 0 {
		produces = docProduces
	}
	out.Produces = produces
	seenParameters := map[string]parameter{}
	for _, p := range op.Parameters {
		key := p.In + "\x00" + p.Name
		if existing, ok := seenParameters[key]; ok {
			if !document.EqualJSON(existing, p) {
				fmt.Fprintf(os.Stderr, "warn: diverging duplicate parameter %q in %s %s (kept first)\n", p.Name, out.Method, path.path)
			}
			continue
		}
		seenParameters[key] = p
		if p.In == "body" {
			out.RequestBody = &rawir.RawRequestBody{Required: p.Required, Schema: convertSchema(p.Schema)}
			continue
		}
		raw := rawir.RawParameter{
			Name:        p.Name,
			In:          p.In,
			Required:    p.Required,
			Type:        p.Type,
			Description: p.Description,
			Default:     document.String(p.Default),
			Enum:        document.Strings(p.Enum),
			Format:      p.Format,
			Deprecated:  p.Deprecated,
		}
		if p.Type == "array" && (p.In == "query" || p.In == "path") {
			style, explode := swaggerCollection(p.CollectionFormat, p.In)
			raw.Style = style
			raw.Explode = &explode
		}
		out.Parameters = append(out.Parameters, raw)
	}
	for code, resp := range op.Responses {
		out.Responses[code] = &rawir.RawResponse{Schema: convertSchema(resp.Schema)}
	}
	sec := globalSecurity
	if op.Security != nil {
		sec = *op.Security
	}
	out.Security = document.Security(sec, schemes)
	return out
}

func swaggerCollection(format, in string) (string, bool) {
	switch format {
	case "ssv":
		if in == "path" {
			return format, false
		}
		return "spaceDelimited", false
	case "pipes":
		if in == "path" {
			return format, false
		}
		return "pipeDelimited", false
	case "tsv":
		return "tabDelimited", false
	case "multi":
		return "form", true
	default:
		if format != "" && format != "csv" {
			return format, false
		}
		if in == "query" {
			return "form", false
		}
		return "simple", false
	}
}

func convertSchema(s *schemaNode) *rawir.RawSchema {
	if s == nil {
		return nil
	}
	out := &rawir.RawSchema{
		Ref:         s.Ref,
		Type:        s.Type,
		Description: s.Description,
		Format:      s.Format,
		Enum:        document.Strings(s.Enum),
		Nullable:    s.Nullable,
		ReadOnly:    s.ReadOnly,
	}
	if len(s.Properties) > 0 {
		out.Properties = make(map[string]*rawir.RawSchema, len(s.Properties))
		for k, v := range s.Properties {
			out.Properties[k] = convertSchema(v)
		}
	}
	if len(s.Required) > 0 {
		out.Required = append([]string(nil), s.Required...)
	}
	if s.Items != nil {
		out.Items = convertSchema(s.Items)
	}
	for _, child := range s.AllOf {
		out.ResponseAllOf = append(out.ResponseAllOf, convertSchema(child))
	}
	if s.AdditionalProperties != nil {
		out.AdditionalProperties = &rawir.RawAdditionalProperties{
			Allowed: s.AdditionalProperties.Allowed,
			Schema:  convertSchema(s.AdditionalProperties.Schema),
		}
	}
	return out
}
