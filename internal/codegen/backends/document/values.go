package document

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/lathe-cli/lathe/internal/codegen/rawir"
)

func String(value any) string {
	if value == nil {
		return ""
	}
	return fmt.Sprint(value)
}

func Strings(values []any) []string {
	if len(values) == 0 {
		return nil
	}
	out := make([]string, len(values))
	for i, value := range values {
		out[i] = fmt.Sprint(value)
	}
	return out
}

func EqualJSON(a, b any) bool {
	left, leftErr := json.Marshal(a)
	right, rightErr := json.Marshal(b)
	return leftErr == nil && rightErr == nil && bytes.Equal(left, right)
}

type SecurityScheme struct {
	Type   string `json:"type" yaml:"type"`
	Scheme string `json:"scheme,omitempty" yaml:"scheme,omitempty"`
	In     string `json:"in,omitempty" yaml:"in,omitempty"`
	Name   string `json:"name,omitempty" yaml:"name,omitempty"`
}

func Security(requirements []map[string][]string, override *[]map[string][]string, schemes map[string]SecurityScheme) []rawir.RawSecurityReq {
	if override != nil {
		requirements = *override
	}
	if requirements == nil {
		return nil
	}
	out := make([]rawir.RawSecurityReq, 0, len(requirements))
	for _, requirement := range requirements {
		var raw rawir.RawSecurityReq
		for _, name := range slices.Sorted(maps.Keys(requirement)) {
			def := schemes[name]
			typ := def.Type
			scheme := strings.ToLower(def.Scheme)
			if strings.EqualFold(typ, "basic") {
				typ = "http"
				scheme = "basic"
			}
			raw.Schemes = append(raw.Schemes, rawir.RawSecurityScheme{
				Name:   name,
				Type:   typ,
				Scheme: scheme,
				In:     def.In,
				Param:  def.Name,
				Scopes: append([]string(nil), requirement[name]...),
			})
		}
		out = append(out, raw)
	}
	return out
}

func MergeNamed[T any](dst, add map[string]T, kind, module, origin string) {
	for _, k := range slices.Sorted(maps.Keys(add)) {
		v := add[k]
		if existing, exists := dst[k]; exists {
			if !EqualJSON(existing, v) {
				fmt.Fprintf(os.Stderr, "warn: %s: diverging %s %q in %s (kept first)\n", module, kind, k, origin)
			}
			continue
		}
		dst[k] = v
	}
}

type Tag struct {
	Name        string `json:"name" yaml:"name"`
	Description string `json:"description" yaml:"description"`
}

func SchemaProperties[T any](properties map[string]*T, convert func(*T) *rawir.RawSchema) map[string]*rawir.RawSchema {
	if len(properties) == 0 {
		return nil
	}
	out := make(map[string]*rawir.RawSchema, len(properties))
	for name, property := range properties {
		out[name] = convert(property)
	}
	return out
}

func GroupDescriptions(tags []Tag) map[string]string {
	out := make(map[string]string, len(tags))
	for _, tag := range tags {
		out[tag.Name] = tag.Description
	}
	return out
}

func MergeTags(dst, add []Tag, module, origin string) []Tag {
	indices := make(map[string]int, len(dst))
	for i, tag := range dst {
		indices[tag.Name] = i
	}
	for _, tag := range add {
		if i, exists := indices[tag.Name]; exists {
			if dst[i].Description == "" {
				dst[i].Description = tag.Description
			} else if tag.Description != "" && dst[i].Description != tag.Description {
				fmt.Fprintf(os.Stderr, "warn: %s: diverging tag %q in %s (kept first)\n", module, tag.Name, origin)
			}
			continue
		}
		indices[tag.Name] = len(dst)
		dst = append(dst, tag)
	}
	return dst
}
