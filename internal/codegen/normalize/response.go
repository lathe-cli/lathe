package normalize

import (
	"maps"
	"mime"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/lathe-cli/lathe/internal/codegen/rawir"
	"github.com/lathe-cli/lathe/pkg/runtime"
)

func applyRawOutputHints(spec *runtime.CommandSpec, hints *rawir.RawOutputHints) {
	if hints == nil {
		return
	}
	if hints.ListPath != "" {
		spec.Output.ListPath = hints.ListPath
	}
	if hints.ResultPath != "" {
		spec.Output.ResultPath = hints.ResultPath
	}
	if hints.ErrorPath != "" {
		spec.Output.ErrorPath = hints.ErrorPath
	}
	if len(hints.DefaultColumns) > 0 {
		spec.Output.DefaultColumns = append([]string(nil), hints.DefaultColumns...)
	}
	if hints.ResponseMediaType != "" {
		spec.Output.ResponseMediaType = hints.ResponseMediaType
	}
	if hints.Pagination != nil {
		spec.Output.Pagination = &runtime.PaginationHint{
			Strategy:   hints.Pagination.Strategy,
			TokenParam: hints.Pagination.TokenParam,
			TokenField: hints.Pagination.TokenField,
			LimitParam: hints.Pagination.LimitParam,
		}
	}
}

func responseShape(schema *rawir.RawSchema, defs map[string]*rawir.RawSchema) *rawir.RawSchema {
	if schema == nil || schema.Ref == "" && len(schema.AllOf) == 0 && len(schema.ResponseAllOf) == 0 {
		return schema
	}
	shape := &rawir.RawSchema{Properties: map[string]*rawir.RawSchema{}}
	seen := map[*rawir.RawSchema]bool{}
	var collect func(*rawir.RawSchema)
	collect = func(s *rawir.RawSchema) {
		if s == nil || seen[s] {
			return
		}
		seen[s] = true
		s = responseComposition(s)
		if shape.Type == "" {
			shape.Type = s.Type
		}
		if shape.Items == nil {
			shape.Items = s.Items
		}
		for key, property := range s.Properties {
			if existing := shape.Properties[key]; existing != nil && existing != property {
				property = &rawir.RawSchema{AllOf: []*rawir.RawSchema{existing, property}}
			}
			shape.Properties[key] = property
		}
		if s.Ref != "" {
			collect(rawir.Resolve(s, defs))
		}
		for _, child := range s.AllOf {
			collect(child)
		}
	}
	collect(schema)
	return shape
}

func deriveList(s *rawir.RawSchema, defs map[string]*rawir.RawSchema, paginated bool) (string, string) {
	if s == nil {
		return "", ""
	}
	if s.Type == "array" && s.Items != nil {
		return "", s.Items.Ref
	}
	arrayItems := func(key string) *rawir.RawSchema {
		field := responseShape(s.Properties[key], defs)
		if field != nil && field.Type == "array" {
			return field.Items
		}
		return nil
	}
	for _, key := range []string{"items", "data", "list", "result"} {
		if items := arrayItems(key); items != nil {
			return key, items.Ref
		}
	}
	hasDiagnostics := arrayItems("errors") != nil && arrayItems("messages") != nil
	var path, ref string
	for _, key := range slices.Sorted(maps.Keys(s.Properties)) {
		if hasDiagnostics && (key == "errors" || key == "messages") {
			continue
		}
		if items := arrayItems(key); items != nil {
			if paginated {
				return key, items.Ref
			}
			if path != "" {
				return "", ""
			}
			path, ref = key, items.Ref
			continue
		}
		if paginated || paginationTokenFields[key] {
			continue
		}
		switch key {
		case "total", "count", "total_count", "totalCount", "page", "page_size", "pageSize", "offset", "limit", "has_more", "hasMore", "pagination", "meta":
		default:
			return "", ""
		}
	}
	return path, ref
}

const maxDefaultColumns = 6

func defaultColumns(itemRef string, defs map[string]*rawir.RawSchema) []string {
	if itemRef == "" {
		return nil
	}
	if !strings.HasPrefix(itemRef, rawir.RefPrefix) {
		return nil
	}
	item := defs[itemRef[len(rawir.RefPrefix):]]
	if item == nil {
		return nil
	}
	paths := map[string]bool{}
	collectScalarPaths(item, "", 2, paths, defs, map[string]bool{itemRef: true})
	if len(paths) == 0 {
		return nil
	}
	picked := []string{}
	seen := map[string]bool{}
	for _, p := range runtime.PreferredColumns() {
		if paths[p] && !seen[p] {
			picked = append(picked, p)
			seen[p] = true
			if len(picked) >= maxDefaultColumns {
				return picked
			}
		}
	}
	if len(picked) >= maxDefaultColumns {
		return picked
	}
	var rest []string
	for p := range paths {
		if seen[p] {
			continue
		}
		if !strings.Contains(p, ".") {
			rest = append(rest, p)
		}
	}
	sort.Strings(rest)
	for _, p := range rest {
		picked = append(picked, p)
		if len(picked) >= maxDefaultColumns {
			break
		}
	}
	return picked
}

func collectScalarPaths(s *rawir.RawSchema, prefix string, maxDepth int, out map[string]bool, defs map[string]*rawir.RawSchema, visited map[string]bool) {
	if s == nil {
		return
	}
	if s.Ref != "" {
		if visited[s.Ref] {
			return
		}
		visited[s.Ref] = true
		s = rawir.Resolve(s, defs)
		if s == nil {
			return
		}
	}
	if s.Properties == nil {
		return
	}
	for k, v := range s.Properties {
		if v == nil {
			continue
		}
		path := k
		if prefix != "" {
			path = prefix + "." + k
		}
		vv := v
		if v.Ref != "" {
			if visited[v.Ref] {
				continue
			}
			vv = rawir.Resolve(v, defs)
			if vv == nil {
				continue
			}
		}
		if vv.Type == "array" {
			continue
		}
		if vv.Type == "object" || len(vv.Properties) > 0 {
			if strings.Count(path, ".")+1 < maxDepth {
				next := visited
				if v.Ref != "" {
					next = maps.Clone(visited)
					next[v.Ref] = true
				}
				collectScalarPaths(vv, path, maxDepth, out, defs, next)
			}
			continue
		}
		out[path] = true
	}
}

func binaryResponse(op rawir.RawOperation, responseMediaType string, schemas map[string]*rawir.RawSchema) bool {
	base := baseMediaType(responseMediaType)
	if base == "" || isJSONMediaType(base) || streamingStrategy(base) != "" {
		return false
	}
	if binaryBlockedByOtherStatus(op) {
		return false
	}
	return binarySchemas(op, schemas) || binaryMediaBase(base)
}

func binaryBlockedByOtherStatus(op rawir.RawOperation) bool {
	for code, response := range op.Responses {
		if !is2xxStatus(code) {
			continue
		}
		if response == nil || response.MediaType == "" {
			continue
		}
		if isJSONMediaType(response.MediaType) || streamingStrategy(response.MediaType) != "" {
			return true
		}
	}
	return false
}

func is2xxStatus(code string) bool {
	if strings.EqualFold(code, "2XX") {
		return true
	}
	if len(code) != 3 {
		return false
	}
	status, err := strconv.Atoi(code)
	return err == nil && status >= 200 && status <= 299
}

func binarySchemas(op rawir.RawOperation, schemas map[string]*rawir.RawSchema) bool {
	responses := successResponses(op)
	if len(responses) == 0 {
		return false
	}
	for _, response := range responses {
		if response == nil || response.Schema == nil || !binaryResolvedSchema(rawir.Resolve(response.Schema, schemas)) {
			return false
		}
	}
	return true
}

func binaryResolvedSchema(schema *rawir.RawSchema) bool {
	if schema == nil {
		return false
	}
	if schema.Type == "file" {
		return true
	}
	return schema.Type == "string" && schema.Format == "binary"
}

func binaryMediaBase(base string) bool {
	switch base {
	case "application/octet-stream", "application/pdf", "application/zip", "application/gzip":
		return true
	}
	typ, sub, ok := strings.Cut(base, "/")
	if !ok {
		return false
	}
	switch typ {
	case "image", "audio", "video", "font":
		return !strings.HasSuffix(sub, "+xml")
	default:
		return false
	}
}

func deriveResponseMediaType(op rawir.RawOperation) string {
	responses := successResponses(op)
	if len(responses) == 0 {
		return ""
	}
	if r, ok := op.Responses["200"]; ok {
		if r != nil && r.MediaType != "" {
			return r.MediaType
		}
		if len(op.Produces) > 0 {
			return op.Produces[0]
		}
		return ""
	}

	mediaType := ""
	for _, response := range responses {
		mediaTypes := responseMediaTypes(op, response)
		if len(mediaTypes) != 1 {
			return ""
		}
		if mediaType == "" {
			mediaType = mediaTypes[0]
			continue
		}
		if mediaType != mediaTypes[0] {
			return ""
		}
	}
	return mediaType
}

var paginationTokenParams = map[string]bool{
	"page_token": true, "pageToken": true,
	"cursor": true, "after": true,
	"offset": true, "page": true,
}

var paginationLimitParams = map[string]bool{
	"limit": true, "page_size": true, "pageSize": true,
	"per_page": true, "perPage": true, "maxResults": true,
}

var paginationTokenFields = map[string]bool{
	"next_page_token": true, "nextPageToken": true,
	"next_cursor": true, "nextCursor": true,
	"cursor": true,
}

func derivePagination(op rawir.RawOperation, schema *rawir.RawSchema) *runtime.PaginationHint {
	if op.Method != "GET" || schema == nil {
		return nil
	}
	var tokenParam, limitParam string
	for _, p := range op.Parameters {
		if p.In != "query" {
			continue
		}
		if paginationTokenParams[p.Name] {
			tokenParam = p.Name
		}
		if paginationLimitParams[p.Name] {
			limitParam = p.Name
		}
	}
	if tokenParam == "" {
		return nil
	}

	hint := &runtime.PaginationHint{Strategy: "cursor", TokenParam: tokenParam, LimitParam: limitParam}
	switch tokenParam {
	case "page":
		hint.Strategy = runtime.PaginationStrategyPage
		return hint
	case "offset":
		hint.Strategy = "offset"
		return hint
	}
	for _, k := range slices.Sorted(maps.Keys(schema.Properties)) {
		if paginationTokenFields[k] {
			hint.TokenField = k
			break
		}
	}
	return hint
}

var streamingMediaTypes = map[string]string{
	"text/event-stream":       "sse",
	"application/x-ndjson":    "ndjson",
	"application/stream+json": "ndjson",
}

func deriveStreaming(op rawir.RawOperation) *runtime.StreamingHint {
	responses := successResponses(op)
	if len(responses) == 0 {
		return nil
	}
	strategy := ""
	for _, response := range responses {
		mediaTypes := responseMediaTypes(op, response)
		if len(mediaTypes) == 0 {
			return nil
		}
		for _, mediaType := range mediaTypes {
			current := streamingStrategy(mediaType)
			if current == "" {
				return nil
			}
			if strategy == "" {
				strategy = current
				continue
			}
			if strategy != current {
				return nil
			}
		}
	}
	return &runtime.StreamingHint{Strategy: strategy}
}

func successResponses(op rawir.RawOperation) []*rawir.RawResponse {
	if response, ok := op.Responses["200"]; ok {
		return []*rawir.RawResponse{response}
	}
	codes := make([]string, 0, len(op.Responses))
	for code := range op.Responses {
		if len(code) != 3 {
			continue
		}
		status, err := strconv.Atoi(code)
		if err == nil && status >= 200 && status <= 299 {
			codes = append(codes, code)
		}
	}
	sort.Strings(codes)
	responses := make([]*rawir.RawResponse, 0, len(codes))
	for _, code := range codes {
		responses = append(responses, op.Responses[code])
	}
	return responses
}

func responseMediaTypes(op rawir.RawOperation, response *rawir.RawResponse) []string {
	if response != nil && response.MediaType != "" {
		return []string{response.MediaType}
	}
	seen := map[string]bool{}
	var mediaTypes []string
	for _, mediaType := range op.Produces {
		if mediaType != "" && !seen[mediaType] {
			seen[mediaType] = true
			mediaTypes = append(mediaTypes, mediaType)
		}
	}
	return mediaTypes
}

func compatibleResponseSchema(op rawir.RawOperation, defs map[string]*rawir.RawSchema) *rawir.RawSchema {
	responses := successResponses(op)
	if len(responses) == 0 {
		return nil
	}
	for _, response := range responses {
		if response == nil || response.Schema == nil {
			return nil
		}
		for _, mediaType := range responseMediaTypes(op, response) {
			if !isJSONMediaType(mediaType) || streamingStrategy(mediaType) != "" {
				return nil
			}
		}
	}
	if len(responses) == 1 {
		return responseShape(responses[0].Schema, defs)
	}
	var first *runtime.SchemaSpec
	var firstDefs map[string]*runtime.SchemaSpec
	for i, response := range responses {
		builder := newSchemaGraphBuilder(defs, false)
		current := builder.compile(response.Schema)
		if i == 0 {
			first = current
			firstDefs = builder.defs
			continue
		}
		if !reflect.DeepEqual(first, current) || !reflect.DeepEqual(firstDefs, builder.defs) {
			return nil
		}
	}
	return responseShape(responses[0].Schema, defs)
}

func isJSONMediaType(mediaType string) bool {
	mediaType = baseMediaType(mediaType)
	return mediaType == "application/json" || strings.HasPrefix(mediaType, "application/") && strings.HasSuffix(mediaType, "+json")
}

func streamingStrategy(mediaType string) string {
	return streamingMediaTypes[baseMediaType(mediaType)]
}

func baseMediaType(mediaType string) string {
	base, _, err := mime.ParseMediaType(mediaType)
	if err != nil {
		return ""
	}
	return strings.ToLower(base)
}

func deriveSecurity(op rawir.RawOperation) *runtime.SecurityHint {
	if op.Security == nil {
		return nil
	}
	hint := &runtime.SecurityHint{Public: len(op.Security) == 0}
	seen := map[string]bool{}
	for _, req := range op.Security {
		var out runtime.SecurityRequirement
		for _, s := range req.Schemes {
			out.Schemes = append(out.Schemes, runtime.SecurityScheme{
				Name:   s.Name,
				Type:   s.Type,
				Scheme: s.Scheme,
				In:     s.In,
				Param:  s.Param,
				Scopes: append([]string(nil), s.Scopes...),
			})
			for _, scope := range s.Scopes {
				if !seen[scope] {
					seen[scope] = true
					hint.Scopes = append(hint.Scopes, scope)
				}
			}
		}
		hint.Public = hint.Public || len(out.Schemes) == 0
		hint.Requirements = append(hint.Requirements, out)
	}
	sort.Strings(hint.Scopes)
	return hint
}
