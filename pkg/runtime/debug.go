package runtime

import (
	"encoding/json"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

type debugTransport struct {
	inner                http.RoundTripper
	sensitiveQueryParams map[string]bool
	streaming            bool
}

func (d *debugTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	fmt.Fprintf(os.Stderr, "> %s request host=%s\n\n", req.Method, req.URL.Host)

	start := time.Now()
	resp, err := d.inner.RoundTrip(req)
	elapsed := time.Since(start)

	if err != nil {
		fmt.Fprintf(os.Stderr, "< request failed (%s)\n\n", elapsed)
		return nil, err
	}

	fmt.Fprintf(os.Stderr, "< HTTP %d (%s)\n", resp.StatusCode, elapsed)
	fmt.Fprintln(os.Stderr)

	return resp, nil
}

func redactDebugURL(u *url.URL, sensitive map[string]bool) string {
	if u == nil {
		return ""
	}
	redacted := *u
	redacted.RawQuery = redactDebugQuery(redacted.RawQuery, sensitive)
	return redacted.Redacted()
}

func redactDebugQuery(raw string, sensitive map[string]bool) string {
	parts := strings.Split(raw, "&")
	changed := false
	for i, part := range parts {
		redacted, partChanged := redactDebugQuerySegments(part, sensitive)
		if partChanged {
			parts[i] = redacted
			changed = true
		}
	}
	if !changed {
		return raw
	}
	return strings.Join(parts, "&")
}

func redactDebugQuerySegments(part string, sensitive map[string]bool) (string, bool) {
	segments := strings.Split(part, ";")
	changed := false
	for i, segment := range segments {
		name, _, ok := strings.Cut(segment, "=")
		if !ok {
			continue
		}
		decoded, err := url.QueryUnescape(name)
		if err != nil {
			decoded = name
		}
		if sensitive[strings.ToLower(decoded)] || isSensitiveDebugQueryName(decoded) {
			segments[i] = name + "=" + url.QueryEscape("***")
			changed = true
		}
	}
	if !changed {
		return part, false
	}
	return strings.Join(segments, ";"), true
}

func isSensitiveDebugQueryName(name string) bool {
	n := sensitiveNameKey(name)
	switch n {
	case "authorization", "proxyauthorization", "token", "key", "apikey", "xapikey", "accesstoken", "idtoken", "refreshtoken", "authtoken", "oauthtoken", "bearertoken", "privatekey", "sessiontoken", "securitytoken", "xamzsecuritytoken", "sig":
		return true
	}
	for _, marker := range []string{"secret", "password", "credential", "signature"} {
		if strings.Contains(n, marker) {
			return true
		}
	}
	return false
}

func redactDebugURLString(raw string, sensitive map[string]bool) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return "<invalid URL>"
	}
	return redactDebugURL(parsed, sensitive)
}

func redactDebugHeader(name, value string, sensitive map[string]bool) string {
	if strings.EqualFold(name, "location") || strings.EqualFold(name, "content-location") {
		return redactDebugURLString(value, sensitive)
	}
	if isSensitiveDebugName(name) {
		return "***"
	}
	return value
}

func isSensitiveDebugName(name string) bool {
	n := strings.ToLower(name)
	switch n {
	case "authorization", "proxy-authorization", "cookie", "set-cookie", "x-api-key", "sig":
		return true
	}
	for _, marker := range []string{"token", "key", "secret", "password", "credential", "signature"} {
		if strings.Contains(n, marker) {
			return true
		}
	}
	return false
}

func redactDebugBody(contentType string, body []byte, sensitive map[string]bool) []byte {
	return redactDebugBodyWithSchema(contentType, body, sensitive, nil, nil, "")
}

func redactDebugBodyForSpec(s CommandSpec, contentType string, body []byte) []byte {
	var schema *SchemaSpec
	var defs map[string]*SchemaSpec
	mergePath := ""
	if s.RequestBody != nil {
		schema = s.RequestBody.Schema
		defs = s.RequestBody.Defs
		mergePath = s.RequestBody.MergePath
	}
	return redactDebugBodyWithSchema(contentType, body, sensitiveBodyFields(s), schema, defs, mergePath)
}

func redactDebugBodyWithSchema(contentType string, body []byte, sensitive map[string]bool, schema *SchemaSpec, defs map[string]*SchemaSpec, mergePath string) []byte {
	if len(body) == 0 {
		return body
	}
	mt, _, _ := mime.ParseMediaType(contentType)
	if (mt == "application/json" || strings.HasSuffix(mt, "+json")) && json.Valid(body) {
		if v, err := decodeNumberPreserving(body); err == nil {
			if redactDebugJSONAtWithSchema(v, nil, nil, sensitive, schema, defs, mergePath) {
				redacted, err := json.Marshal(v)
				if err == nil {
					return redacted
				}
			}
		}
	}
	return []byte(redactDebugText(string(body)))
}

func redactDebugJSONAtWithSchema(v any, path []string, segs []pathSegment, sensitive map[string]bool, schema *SchemaSpec, defs map[string]*SchemaSpec, mergePath string) bool {
	switch tv := v.(type) {
	case map[string]any:
		changed := false
		envVarPair := isDebugEnvVarPair(path, tv)
		for k, child := range tv {
			childPath := append(path[:len(path):len(path)], k)
			childSegs := append(segs[:len(segs):len(segs)], pathSegment{key: k, idx: -1})
			if len(sensitive) > 0 && sensitive[strings.Join(childPath, ".")] {
				tv[k] = "***"
				changed = true
				continue
			}
			if schema != nil && isSensitiveJSONLeaf(child, childSegs, schema, defs, mergePath) {
				tv[k] = "***"
				changed = true
				continue
			}
			if envVarPair && strings.EqualFold(k, "value") {
				tv[k] = "***"
				changed = true
				continue
			}
			if envVarPair && strings.EqualFold(k, "key") {
				continue
			}
			if isSensitiveDebugName(k) {
				tv[k] = "***"
				changed = true
				continue
			}
			if redactDebugJSONAtWithSchema(child, childPath, childSegs, sensitive, schema, defs, mergePath) {
				changed = true
			}
		}
		return changed
	case []any:
		changed := false
		for i, child := range tv {
			var childSegs []pathSegment
			if len(segs) == 0 || segs[len(segs)-1].idx >= 0 {
				childSegs = append(segs[:len(segs):len(segs)], pathSegment{key: "", idx: i})
			} else {
				childSegs = append([]pathSegment(nil), segs...)
				childSegs[len(childSegs)-1].idx = i
			}
			if schema != nil && isSensitiveJSONLeaf(child, childSegs, schema, defs, mergePath) {
				tv[i] = "***"
				changed = true
				continue
			}
			if redactDebugJSONAtWithSchema(child, path, childSegs, sensitive, schema, defs, mergePath) {
				changed = true
			}
		}
		return changed
	default:
		return false
	}
}

func isSensitiveJSONLeaf(child any, segs []pathSegment, schema *SchemaSpec, defs map[string]*SchemaSpec, mergePath string) bool {
	if _, isMap := child.(map[string]any); isMap {
		return false
	}
	if _, isArr := child.([]any); isArr {
		return false
	}
	if sensitiveSchemaPathWithDefs(schema, defs, segs) {
		return true
	}
	if mergePath != "" {
		prefixSegs, err := parsePath(mergePath)
		if err == nil && len(prefixSegs) > 0 && len(segs) >= len(prefixSegs) {
			last := len(prefixSegs) - 1
			match := true
			for i := 0; i < last; i++ {
				if segs[i] != prefixSegs[i] {
					match = false
					break
				}
			}
			if match {
				if segs[last] == prefixSegs[last] && len(segs) > len(prefixSegs) {
					if sensitiveSchemaPathWithDefs(schema, defs, segs[len(prefixSegs):]) {
						return true
					}
				} else if prefixSegs[last].idx == -1 && segs[last].key == prefixSegs[last].key && segs[last].idx >= 0 {
					rel := make([]pathSegment, 0, len(segs)-last)
					rel = append(rel, pathSegment{key: "", idx: segs[last].idx})
					rel = append(rel, segs[len(prefixSegs):]...)
					if sensitiveSchemaPathWithDefs(schema, defs, rel) {
						return true
					}
				}
			}
		}
	}
	return false
}

func sensitiveBodyFields(s CommandSpec) map[string]bool {
	out := map[string]bool{}
	for _, p := range s.Params {
		if (p.In == InBody || p.In == InVariable) && isSensitiveStringParam(p) {
			out[p.Name] = true
			if p.In == InVariable && s.RequestBody != nil && s.RequestBody.MergePath != "" {
				out[joinBodyPath(s.RequestBody.MergePath, p.Name)] = true
			}
		}
	}
	if s.RequestBody == nil || s.RequestBody.Schema == nil {
		return out
	}
	collectSensitiveBodyFields(s.RequestBody.Schema, s.RequestBody.Defs, out, map[*SchemaSpec]bool{})
	return out
}

func collectSensitiveBodyFields(s *SchemaSpec, defs map[string]*SchemaSpec, out map[string]bool, visited map[*SchemaSpec]bool) {
	if s == nil || visited[s] {
		return
	}
	visited[s] = true
	if resolved := resolveSchema(s, defs); resolved != nil && resolved != s {
		collectSensitiveBodyFields(resolved, defs, out, visited)
		return
	}
	collectSensitiveBodyFields(s.Items, defs, out, visited)
	for name, schema := range s.Properties {
		if schemaUsesDirectPasswordFormat(schema, defs, map[*SchemaSpec]bool{}) {
			out[name] = true
		}
	}
	for _, variants := range [][]*SchemaSpec{s.AnyOf, s.OneOf, s.AllOf} {
		for _, variant := range variants {
			collectSensitiveBodyFields(variant, defs, out, visited)
		}
	}
}

func schemaUsesDirectPasswordFormat(s *SchemaSpec, defs map[string]*SchemaSpec, visited map[*SchemaSpec]bool) bool {
	if s == nil || visited[s] {
		return false
	}
	visited[s] = true
	if resolved := resolveSchema(s, defs); resolved != nil && resolved != s {
		return schemaUsesDirectPasswordFormat(resolved, defs, visited)
	}
	if strings.EqualFold(s.Format, "password") || schemaUsesDirectPasswordFormat(s.Items, defs, visited) {
		return true
	}
	for _, variants := range [][]*SchemaSpec{s.AnyOf, s.OneOf, s.AllOf} {
		for _, variant := range variants {
			if schemaUsesDirectPasswordFormat(variant, defs, visited) {
				return true
			}
		}
	}
	return false
}

func isDebugEnvVarPair(path []string, v map[string]any) bool {
	if len(path) == 0 || !isDebugEnvVarContainer(path[len(path)-1]) {
		return false
	}
	_, hasKey := v["key"]
	_, hasValue := v["value"]
	return hasKey && hasValue
}

func isDebugEnvVarContainer(name string) bool {
	n := strings.NewReplacer("_", "", "-", "").Replace(strings.ToLower(name))
	return n == "env" || n == "envvars" || n == "environmentvariables"
}

func redactDebugText(s string) string {
	fields := strings.FieldsFunc(s, func(r rune) bool {
		return r == '&' || r == ';' || r == '\n' || r == '\r'
	})
	for _, field := range fields {
		name, value, ok := strings.Cut(field, "=")
		if !ok || !isSensitiveDebugName(strings.TrimSpace(name)) || value == "" {
			continue
		}
		s = strings.ReplaceAll(s, field, name+"=***")
	}
	return s
}
