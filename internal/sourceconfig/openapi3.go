package sourceconfig

import (
	"fmt"
	"maps"
	"net/url"
	"path"
	"slices"
	"strings"
	"unicode"
)

func validateOpenAPI3Policy(cfg *OpenAPI3Config) error {
	for _, key := range slices.Sorted(maps.Keys(cfg.SchemaRefs)) {
		if strings.ContainsFunc(key, unicode.IsControl) || strings.ContainsFunc(key, unicode.IsSpace) {
			return fmt.Errorf("openapi3.schema_refs keys must not contain whitespace or control characters")
		}
		u, err := url.Parse(key)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || strings.Contains(key, "\\") {
			return fmt.Errorf("openapi3.schema_refs keys must be absolute HTTPS URLs with a host")
		}
		if u.User != nil {
			return fmt.Errorf("openapi3.schema_refs keys must not contain user information")
		}
		if strings.Contains(key, "?") {
			return fmt.Errorf("openapi3.schema_refs keys must not contain a query")
		}
		if strings.Contains(key, "#") {
			return fmt.Errorf("openapi3.schema_refs keys must not contain a fragment")
		}
		rel := cfg.SchemaRefs[key]
		if err := validateSchemaPath(rel); err != nil {
			return err
		}
		for _, file := range cfg.Files {
			primary := path.Clean(strings.ReplaceAll(file, "\\", "/"))
			if rel == primary || strings.HasPrefix(rel, primary+"/") || strings.HasPrefix(primary, rel+"/") {
				return fmt.Errorf("openapi3.schema_refs paths must not overlap openapi3.files")
			}
		}
	}
	if cfg.Expose != nil {
		if len(cfg.Expose.OperationIDs) == 0 && len(cfg.Expose.Tags) == 0 {
			return fmt.Errorf("openapi3.expose requires non-empty operation_ids or tags")
		}
		for _, field := range []struct {
			name   string
			values []string
		}{{"operation_ids", cfg.Expose.OperationIDs}, {"tags", cfg.Expose.Tags}} {
			seen := map[string]bool{}
			for _, value := range field.values {
				if strings.TrimSpace(value) == "" {
					return fmt.Errorf("openapi3.expose.%s must not contain empty values", field.name)
				}
				if seen[value] {
					return fmt.Errorf("openapi3.expose.%s contains duplicate %q", field.name, value)
				}
				seen[value] = true
			}
		}
	}
	for _, tag := range slices.Sorted(maps.Keys(cfg.TagGroups)) {
		group := cfg.TagGroups[tag]
		if strings.TrimSpace(tag) == "" {
			return fmt.Errorf("openapi3.tag_groups must not contain an empty tag")
		}
		if !validOpenAPIGroup(group) {
			return fmt.Errorf("openapi3.tag_groups entry %q requires a group path with valid slash-separated command names", tag)
		}
	}
	return nil
}

func validOpenAPIGroup(group string) bool {
	for _, segment := range strings.Split(group, "/") {
		if segment == "" || segment == "." || segment == ".." || strings.HasPrefix(segment, "-") {
			return false
		}
		for _, r := range segment {
			if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-' {
				continue
			}
			return false
		}
	}
	return true
}
