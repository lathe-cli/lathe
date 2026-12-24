package normalize

import (
	"fmt"
	"maps"
	"mime"
	"slices"
	"strings"

	"github.com/lathe-cli/lathe/internal/codegen/rawir"
	"github.com/lathe-cli/lathe/internal/commandname"
	"github.com/lathe-cli/lathe/internal/mediatype"
	"github.com/lathe-cli/lathe/pkg/runtime"
)

func parameter(p rawir.RawParameter) runtime.ParamSpec {
	if p.In == runtime.InFormData && p.Type == "file" && p.Format == "" {
		p.Format = "binary"
	}
	spec := runtime.ParamSpec{
		Name: p.Name, Flag: camelToKebab(p.Name), In: p.In, GoType: "string", Help: helpText(p),
		PathPattern: p.PathPattern,
		Required:    p.Required, Default: p.Default, Enum: append([]string(nil), p.Enum...), ItemEnum: append([]string(nil), p.ItemEnum...), Format: p.Format, Deprecated: p.Deprecated,
	}
	switch p.In {
	case runtime.InPath:
		spec.Required = true
		if p.Type == "array" {
			spec.GoType = "[]string"
		}
	case runtime.InQuery, runtime.InFormData, runtime.InVariable:
		switch p.Type {
		case "integer":
			spec.GoType = "int64"
		case "boolean":
			spec.GoType = "bool"
		case "array":
			if p.In != runtime.InFormData {
				spec.GoType = "[]string"
			}
		}
		if p.In == runtime.InVariable {
			spec.Flag = variableFlagBase(p.Name)
			if typ := map[string]string{"number": "float64", "integer-array": "[]int64", "number-array": "[]float64", "boolean-array": "[]bool", "string-array": "[]string"}[p.Type]; typ != "" {
				spec.GoType = typ
			}
		}
	}
	applySerialization(&spec, p)
	return spec
}

func applySerialization(spec *runtime.ParamSpec, p rawir.RawParameter) {
	switch p.In {
	case runtime.InPath, runtime.InQuery, runtime.InHeader, runtime.InCookie:
	default:
		return
	}
	spec.AllowReserved = p.AllowReserved && p.In == runtime.InQuery
	style, explode, err := serialization(p)
	if err != nil || defaultSerialization(p.In, style, explode) {
		return
	}
	spec.Style = style
	spec.Explode = explode
}

func VariableFlagName(name string) string {
	return shellFlagName(variableFlagBase(name))
}

func variableFlagBase(name string) string {
	return strings.ReplaceAll(camelToKebab(name), ".", "-")
}

func shellFlagName(name string) string {
	return strings.Trim(collapseDashes(strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '.' {
			return r
		}
		return '-'
	}, name)), "-")
}

func normalizeParamFlags(params []runtime.ParamSpec) {
	desired := make([]string, len(params))
	desiredCount := make(map[string]int, len(params))
	used := make(map[string]bool, len(params))
	for i, param := range params {
		desired[i] = shellFlagName(param.Flag)
		desiredCount[desired[i]]++
		used[param.Flag] = true
		for _, alias := range param.Aliases {
			used[alias] = true
		}
	}
	for i := range params {
		original := params[i].Flag
		candidate := desired[i]
		legacy := strings.Trim(collapseDashes(strings.ReplaceAll(original, "_", "-")), "-")
		if candidate == legacy {
			if candidate == "" || candidate == original || desiredCount[candidate] > 1 {
				continue
			}
		} else {
			if candidate == "" {
				candidate = "param"
			}
			base := candidate
			for n := 2; used[candidate] || desiredCount[candidate] > 1 || candidate != base && desiredCount[candidate] > 0; n++ {
				candidate = fmt.Sprintf("%s-%d", base, n)
			}
		}
		params[i].Aliases = append(params[i].Aliases, original)
		params[i].Flag = candidate
		used[candidate] = true
	}
}

func multipartBodyParams(body *rawir.RawRequestBody, defs map[string]*rawir.RawSchema) ([]runtime.ParamSpec, []string) {
	if !mediatype.IsMultipart(body.MediaType) {
		return nil, nil
	}
	properties, requiredNames, ok := multipartObjectFields(body.Schema, defs)
	if !ok || len(properties) == 0 {
		return nil, nil
	}
	required := make(map[string]bool, len(requiredNames))
	for _, name := range requiredNames {
		required[name] = true
	}
	names := slices.Sorted(maps.Keys(properties))
	out := make([]runtime.ParamSpec, 0, len(names))
	var unsupported []string
	for _, name := range names {
		rawProperty := properties[name]
		if schemaReadOnly(rawProperty, defs, map[string]bool{}) {
			continue
		}
		property := multipartPropertySchema(rawProperty, defs)
		goType, format, defaultType, partOK := multipartPart(property, defs)
		if !partOK {
			unsupported = append(unsupported, name)
			continue
		}
		declaredFormat := ""
		propertyType := ""
		description := ""
		var enum []string
		if property != nil {
			declaredFormat = property.Format
			propertyType = property.Type
			description = property.Description
			enum = append([]string(nil), property.Enum...)
		}
		if format == "binary" {
			declaredFormat = "binary"
		}
		spec := parameter(rawir.RawParameter{
			Name:        name,
			In:          "formData",
			Required:    required[name],
			Description: description,
			Type:        propertyType,
			Format:      declaredFormat,
			Enum:        enum,
		})
		spec.GoType = goType
		if format != "" {
			spec.Format = format
		}
		if itemEnum := multipartItemEnum(property, defs); len(itemEnum) > 0 {
			spec.ItemEnum = itemEnum
		}
		declared := ""
		if body.PartContentTypes != nil {
			declared = body.PartContentTypes[name]
		}
		spec.ContentType = multipartContentType(declared, defaultType)
		out = append(out, spec)
	}
	return out, unsupported
}

const maxMultipartSchemaVisits = 10000

type multipartFieldsResult struct {
	properties map[string]*rawir.RawSchema
	required   []string
	ok         bool
}

type multipartFieldCollector struct {
	defs   map[string]*rawir.RawSchema
	active map[string]bool
	memo   map[*rawir.RawSchema]multipartFieldsResult
	visits int
}

func multipartObjectFields(schema *rawir.RawSchema, defs map[string]*rawir.RawSchema) (map[string]*rawir.RawSchema, []string, bool) {
	collector := &multipartFieldCollector{
		defs:   defs,
		active: map[string]bool{},
		memo:   map[*rawir.RawSchema]multipartFieldsResult{},
	}
	res := collector.collect(schema)
	return res.properties, res.required, res.ok
}

func (c *multipartFieldCollector) collect(schema *rawir.RawSchema) multipartFieldsResult {
	if schema == nil {
		return multipartFieldsResult{}
	}
	c.visits++
	if c.visits > maxMultipartSchemaVisits {
		return multipartFieldsResult{}
	}
	if schema.Ref != "" {
		if c.active[schema.Ref] {
			return multipartFieldsResult{}
		}
		if cached, ok := c.memo[schema]; ok {
			return cached
		}
		c.active[schema.Ref] = true
		defer delete(c.active, schema.Ref)
		resolved := rawir.Resolve(schema, c.defs)
		if resolved == nil {
			return multipartFieldsResult{}
		}
		res := c.collect(resolved)
		if !res.ok {
			return multipartFieldsResult{}
		}
		if multipartSchemaHasKeywords(schema) || len(schema.AllOf) > 0 {
			local := *schema
			local.Ref = ""
			localRes := c.collectWithoutRef(&local)
			if !localRes.ok {
				return multipartFieldsResult{}
			}
			properties, required := mergeMultipartFields(res.properties, res.required, localRes.properties, localRes.required)
			res = multipartFieldsResult{properties: properties, required: required, ok: true}
		}
		c.memo[schema] = res
		return res
	}
	if cached, ok := c.memo[schema]; ok {
		return cached
	}
	res := c.collectWithoutRef(schema)
	if res.ok {
		c.memo[schema] = res
	}
	return res
}

func (c *multipartFieldCollector) collectWithoutRef(schema *rawir.RawSchema) multipartFieldsResult {
	if len(schema.OneOf) > 0 || len(schema.AnyOf) > 0 {
		return multipartFieldsResult{}
	}
	if len(schema.AllOf) > 0 {
		if schema.Type != "" && schema.Type != "object" {
			return multipartFieldsResult{}
		}
		properties := map[string]*rawir.RawSchema{}
		var required []string
		seenRequired := map[string]bool{}
		appendRequired := func(names []string) {
			for _, name := range names {
				if seenRequired[name] {
					continue
				}
				seenRequired[name] = true
				required = append(required, name)
			}
		}
		if schema.Type == "object" || len(schema.Properties) > 0 || schema.AdditionalProperties != nil {
			ownProperties, ownRequired := copyMultipartProperties(schema)
			for name, property := range ownProperties {
				properties[name] = property
			}
			appendRequired(ownRequired)
		}
		for _, child := range schema.AllOf {
			childRes := c.collect(child)
			if !childRes.ok {
				return multipartFieldsResult{}
			}
			for name, property := range childRes.properties {
				if _, ok := properties[name]; !ok {
					properties[name] = property
				}
			}
			appendRequired(childRes.required)
		}
		return multipartFieldsResult{properties: properties, required: required, ok: true}
	}
	if schema.Type == "object" || (schema.Type == "" && (len(schema.Properties) > 0 || schema.AdditionalProperties != nil)) {
		properties, required := copyMultipartProperties(schema)
		return multipartFieldsResult{properties: properties, required: required, ok: true}
	}
	return multipartFieldsResult{}
}

func copyMultipartProperties(schema *rawir.RawSchema) (map[string]*rawir.RawSchema, []string) {
	properties := make(map[string]*rawir.RawSchema, len(schema.Properties))
	for name, property := range schema.Properties {
		properties[name] = property
	}
	return properties, append([]string(nil), schema.Required...)
}

func mergeMultipartFields(base map[string]*rawir.RawSchema, baseRequired []string, extra map[string]*rawir.RawSchema, extraRequired []string) (map[string]*rawir.RawSchema, []string) {
	out := make(map[string]*rawir.RawSchema, len(base)+len(extra))
	for name, property := range base {
		out[name] = property
	}
	for name, property := range extra {
		if _, ok := out[name]; !ok {
			out[name] = property
		}
	}
	seen := make(map[string]bool, len(baseRequired)+len(extraRequired))
	required := make([]string, 0, len(baseRequired)+len(extraRequired))
	for _, name := range baseRequired {
		if seen[name] {
			continue
		}
		seen[name] = true
		required = append(required, name)
	}
	for _, name := range extraRequired {
		if seen[name] {
			continue
		}
		seen[name] = true
		required = append(required, name)
	}
	return out, required
}

func multipartPropertySchema(schema *rawir.RawSchema, defs map[string]*rawir.RawSchema) *rawir.RawSchema {
	return multipartUnwrap(schema, defs, map[string]bool{}, 0)
}

func multipartUnwrap(schema *rawir.RawSchema, defs map[string]*rawir.RawSchema, seen map[string]bool, depth int) *rawir.RawSchema {
	if schema == nil || depth > 16 {
		return schema
	}
	description := schema.Description
	if schema.Ref != "" && len(schema.AllOf) == 0 && !multipartSchemaHasKeywords(schema) {
		if seen[schema.Ref] {
			return schema
		}
		seen[schema.Ref] = true
		defer delete(seen, schema.Ref)
		resolved := rawir.Resolve(schema, defs)
		if resolved == nil {
			return schema
		}
		return overlayMultipartDescription(multipartUnwrap(resolved, defs, seen, depth+1), description)
	}
	if schema.Ref == "" && len(schema.AllOf) == 1 && !multipartSchemaHasKeywords(schema) {
		return overlayMultipartDescription(multipartUnwrap(schema.AllOf[0], defs, seen, depth+1), description)
	}
	return schema
}

func multipartSchemaHasKeywords(schema *rawir.RawSchema) bool {
	return schema.Type != "" || schema.Format != "" || len(schema.Enum) > 0 || len(schema.Properties) > 0 || schema.Items != nil || len(schema.AnyOf) > 0 || len(schema.OneOf) > 0 || schema.AdditionalProperties != nil
}

func overlayMultipartDescription(schema *rawir.RawSchema, description string) *rawir.RawSchema {
	if schema == nil || description == "" || schema.Description == description {
		return schema
	}
	clone := *schema
	clone.Description = description
	return &clone
}

func multipartPart(schema *rawir.RawSchema, defs map[string]*rawir.RawSchema) (goType, format, contentType string, ok bool) {
	if schema == nil {
		return "", "", "", false
	}
	if schema.Format == "binary" && (schema.Type == "" || schema.Type == "string") {
		return "string", "binary", "application/octet-stream", true
	}
	if multipartEmptySchema(schema) {
		return "string", "binary", "application/octet-stream", true
	}
	switch schema.Type {
	case "string", "number":
		return "string", "", "text/plain", true
	case "integer":
		return "int64", "", "text/plain", true
	case "boolean":
		return "bool", "", "text/plain", true
	case "object":
		return "string", "", "application/json", true
	case "array":
		return multipartArrayPart(schema, defs)
	}
	if schema.Type == "" && (len(schema.Properties) > 0 || schema.AdditionalProperties != nil) {
		return "string", "", "application/json", true
	}
	return "", "", "", false
}

func multipartArrayPart(schema *rawir.RawSchema, defs map[string]*rawir.RawSchema) (goType, format, contentType string, ok bool) {
	items := multipartPropertySchema(schema.Items, defs)
	if items == nil || multipartArrayItemsUnsupported(items) {
		return "", "", "", false
	}
	if items.Format == "binary" && (items.Type == "" || items.Type == "string") || multipartEmptySchema(items) {
		return "[]string", "binary", "application/octet-stream", true
	}
	switch items.Type {
	case "string", "number":
		return "[]string", "", "text/plain", true
	case "integer":
		return "[]int64", "", "text/plain", true
	case "boolean":
		return "[]bool", "", "text/plain", true
	default:
		return "", "", "", false
	}
}

func multipartArrayItemsUnsupported(items *rawir.RawSchema) bool {
	if items.Type == "array" || items.Type == "object" {
		return true
	}
	return items.Type == "" && (len(items.Properties) > 0 || items.AdditionalProperties != nil || len(items.AnyOf) > 0 || len(items.OneOf) > 0 || len(items.AllOf) > 0)
}

func multipartEmptySchema(schema *rawir.RawSchema) bool {
	return schema.Ref == "" && schema.Type == "" && schema.Format == "" && len(schema.Properties) == 0 && schema.Items == nil && len(schema.AnyOf) == 0 && len(schema.OneOf) == 0 && len(schema.AllOf) == 0 && schema.AdditionalProperties == nil && len(schema.Enum) == 0
}

func multipartItemEnum(schema *rawir.RawSchema, defs map[string]*rawir.RawSchema) []string {
	if schema == nil || schema.Type != "array" {
		return nil
	}
	items := multipartPropertySchema(schema.Items, defs)
	if items == nil || (items.Type != "string" && items.Type != "number") || len(items.Enum) == 0 {
		return nil
	}
	return append([]string(nil), items.Enum...)
}

func multipartContentType(declared, fallback string) string {
	if strings.TrimSpace(declared) == "" {
		return fallback
	}
	var kept []string
	for _, part := range strings.Split(declared, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		mediaType, params, err := mime.ParseMediaType(part)
		if err != nil || mediaType == "" {
			continue
		}
		formatted := mime.FormatMediaType(mediaType, params)
		if formatted == "" {
			continue
		}
		kept = append(kept, formatted)
	}
	if len(kept) == 0 {
		return fallback
	}
	return strings.Join(kept, ", ")
}

func disambiguatePathParamFlags(params []runtime.ParamSpec) {
	used := make(map[string]bool, len(params))
	nonPath := make(map[string]bool, len(params))
	for _, param := range params {
		used[param.Flag] = true
		if param.In != runtime.InPath && param.In != runtime.InCookie {
			nonPath[param.Name] = true
		}
	}
	for i := range params {
		if params[i].In != runtime.InPath || !nonPath[params[i].Name] {
			continue
		}
		params[i].Flag = commandname.Reserve(used, "path-"+params[i].Flag)
	}
}

func disambiguateCookieParamFlags(params []runtime.ParamSpec) {
	used := make(map[string]bool, len(params))
	for _, param := range params {
		if param.In != runtime.InCookie {
			used[param.Flag] = true
		}
	}
	for i := range params {
		if params[i].In != runtime.InCookie {
			continue
		}
		flag := params[i].Flag
		if used[flag] {
			flag = "cookie-" + flag
		}
		params[i].Flag = commandname.Reserve(used, flag)
	}
}

func disambiguateMultipartParamFlags(existing, body []runtime.ParamSpec) {
	used := make(map[string]bool, len(existing)+len(body))
	for _, param := range existing {
		used[param.Flag] = true
	}
	for i := range body {
		flag := body[i].Flag
		if used[flag] {
			flag = "body-" + flag
		}
		body[i].Flag = commandname.Reserve(used, flag)
	}
}

func helpText(p rawir.RawParameter) string {
	base := strings.TrimSpace(p.Description)
	if base == "" {
		base = p.Name
	}
	base = firstLine(base)
	var parts []string
	parts = append(parts, p.In)
	if p.Required {
		parts = append(parts, "required")
	}
	if p.Format != "" {
		parts = append(parts, p.Format)
	}
	if p.In == "formData" && p.Format == "binary" {
		parts = append(parts, "local file path")
	}
	if len(p.Enum) > 0 {
		parts = append(parts, "one of: "+strings.Join(p.Enum, "|"))
	}
	return fmt.Sprintf("%s (%s)", base, strings.Join(parts, ", "))
}

func FindParam(params []runtime.ParamSpec, value string) (int, int) {
	for _, kind := range []string{"key", "flag", "name"} {
		index, count := -1, 0
		for i, param := range params {
			candidate := param.Name
			switch kind {
			case "key":
				candidate = param.Key()
			case "flag":
				candidate = param.Flag
			}
			if candidate == value {
				index = i
				count++
			}
		}
		if count != 0 {
			return index, count
		}
	}
	return -1, 0
}
