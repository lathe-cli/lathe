package runtime

import (
	"fmt"
	"strings"
)

func validateSensitiveBodySets(spec CommandSpec, sets, stringSets []string) error {
	for i, assignments := range [][]string{sets, stringSets} {
		flag := "--set"
		if i == 1 {
			flag = "--set-str"
		}
		for _, assignment := range assignments {
			path, _, err := parseSet(assignment, flag)
			if err != nil {
				return err
			}
			segments, err := parsePath(path)
			if err != nil {
				return err
			}
			sensitive := false
			hint := "use --file or --file -"
			for _, param := range spec.Params {
				if (param.In != InBody && param.In != InVariable) || !isSensitiveStringParam(param) {
					continue
				}
				if path == param.Name || strings.HasPrefix(path, param.Name+".") || strings.HasPrefix(path, param.Name+"[") {
					sensitive = true
					hint += fmt.Sprintf("; typed input also accepts --%s-env, --%s-file, or --%s-stdin", param.Flag, param.Flag, param.Flag)
				}
			}
			if spec.RequestBody != nil {
				sensitive = sensitive || sensitiveSchemaPathWithDefs(spec.RequestBody.Schema, spec.RequestBody.Defs, segments)
				if spec.RequestBody.MergePath != "" {
					merged, err := parsePath(joinBodyPath(spec.RequestBody.MergePath, path))
					if err != nil {
						return err
					}
					sensitive = sensitive || sensitiveSchemaPathWithDefs(spec.RequestBody.Schema, spec.RequestBody.Defs, merged)
				}
			}
			if sensitive {
				return NewError(CodeUsage, ExitUsage, fmt.Sprintf("sensitive body field %q rejects --set and --set-str", path), hint, nil)
			}
		}
	}
	return nil
}

func sensitiveSchemaPathWithDefs(schema *SchemaSpec, defs map[string]*SchemaSpec, path []pathSegment) bool {
	return sensitiveSchemaPathVisited(schema, defs, path, false, nil)
}

func sensitiveSchemaPathVisited(schema *SchemaSpec, defs map[string]*SchemaSpec, path []pathSegment, arrayItem bool, seen map[string]bool) bool {
	if schema == nil {
		return false
	}
	if strings.EqualFold(schema.Format, "password") {
		return true
	}
	if len(schema.Defs) > 0 && len(defs) == 0 {
		defs = schema.Defs
	}
	if name := SchemaDefName(schema.Ref); name != "" {
		if seen[name] {
			return false
		}
		if target := defs[name]; target != nil {
			next := cloneSeenMap(seen)
			next[name] = true
			return sensitiveSchemaPathVisited(target, defs, path, arrayItem, next)
		}
	}
	for _, alternatives := range [][]*SchemaSpec{schema.AnyOf, schema.OneOf, schema.AllOf} {
		for _, branch := range alternatives {
			if sensitiveSchemaPathVisited(branch, defs, path, arrayItem, seen) {
				return true
			}
		}
	}
	if arrayItem {
		return sensitiveSchemaPathWithDefs(schema.Items, defs, path)
	}
	if len(path) == 0 {
		return false
	}
	segment := path[0]
	if segment.key == "" && segment.idx >= 0 {
		return sensitiveSchemaPathWithDefs(schema.Items, defs, path[1:])
	}
	properties := matchingSchemaProperties(schema, segment.key)
	if len(properties) == 0 && schema.AdditionalProperties != nil && schema.AdditionalProperties.Schema != nil {
		properties = append(properties, schema.AdditionalProperties.Schema)
	}
	for _, property := range properties {
		resolvedProp := resolveSchema(property, defs)
		propFormat := property.Format
		if propFormat == "" && resolvedProp != nil {
			propFormat = resolvedProp.Format
		}
		if isSensitiveStringParam(ParamSpec{Name: segment.key, GoType: "string", Format: propFormat}) {
			return true
		}
		if sensitiveSchemaPathVisited(property, defs, path[1:], segment.idx >= 0, nil) {
			return true
		}
	}
	return false
}

func cloneSeenMap(in map[string]bool) map[string]bool {
	out := make(map[string]bool, len(in)+1)
	for k, v := range in {
		out[k] = v
	}
	return out
}
