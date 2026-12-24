package runtime

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/lathe-cli/lathe/internal/mediatype"
)

type setSchemaBranch struct {
	open             bool
	openArray        bool
	props            map[string]*SchemaSpec
	patterns         []map[string]*SchemaSpec
	additionalSchema *SchemaSpec
	items            *SchemaSpec
}

func validateSetBodyPaths(spec CommandSpec, sets, stringSets []string) error {
	if spec.RequestBody == nil || spec.RequestBody.Schema == nil || spec.RequestBody.RuntimeSchema != nil || !mediatype.SupportsJSONBody(spec.RequestBody.MediaType) {
		return nil
	}
	if len(sets) == 0 && len(stringSets) == 0 {
		return nil
	}
	paths := make([]string, 0, len(sets)+len(stringSets))
	for i, assignments := range [][]string{sets, stringSets} {
		flag := "--set"
		if i == 1 {
			flag = "--set-str"
		}
		for _, kv := range assignments {
			path, _, err := parseSet(kv, flag)
			if err != nil {
				return err
			}
			paths = append(paths, path)
		}
	}
	for _, path := range paths {
		segments, err := parsePath(path)
		if err != nil {
			return err
		}
		if err := validateSchemaSegments(spec, segments, path); err != nil {
			return err
		}
	}
	return nil
}

func validateSchemaSegments(spec CommandSpec, segments []pathSegment, rawPath string) error {
	defs := spec.RequestBody.Defs
	if len(defs) == 0 && len(spec.RequestBody.Schema.Defs) > 0 {
		defs = spec.RequestBody.Schema.Defs
	}
	current := []*SchemaSpec{spec.RequestBody.Schema}
	prefix := ""
	for _, seg := range segments {
		branches := expandSetSchemaBranches(current, defs)
		if len(branches) == 0 {
			return nil
		}
		if seg.key == "" && seg.idx >= 0 {
			var next []*SchemaSpec
			for _, b := range branches {
				if b.openArray {
					return nil
				}
				if b.items != nil {
					next = append(next, b.items)
				}
			}
			if len(next) == 0 {
				target := prefix
				if target == "" {
					target = "(root)"
				}
				return staticBodySchemaError(fmt.Sprintf("body path %q is not an array at %s", rawPath, target))
			}
			prefix += fmt.Sprintf("[%d]", seg.idx)
			current = next
			continue
		}

		var next []*SchemaSpec
		hasArray := false
		known := map[string]bool{}
		for _, b := range branches {
			before := len(next)
			for _, patterns := range b.patterns {
				next = appendMatchingPatterns(next, patterns, seg.key)
			}
			if prop := b.props[seg.key]; prop != nil {
				next = append(next, prop)
			} else if len(next) == before && b.additionalSchema != nil {
				next = append(next, b.additionalSchema)
			}
			if b.open && len(next) == before {
				return nil
			}
			for k := range b.props {
				known[k] = true
			}
			if b.items != nil || b.openArray {
				hasArray = true
			}
		}
		if len(next) == 0 {
			if hasArray && len(known) == 0 {
				example := fmt.Sprintf("[0].%s", seg.key)
				if prefix != "" {
					example = fmt.Sprintf("%s[0].%s", prefix, seg.key)
				}
				return staticBodySchemaError(fmt.Sprintf("body path %q expects an array index (for example %s)", rawPath, example))
			}
			detail := formatUnknownBodyFieldDetail(rawPath, prefix, seg.key, slices.Sorted(maps.Keys(known)))
			if spec.RequestBody.Template == "" {
				return staticBodySchemaUsageError(bodyUsageDetail("%[4]s; use --%[1]s for raw JSON", detail))
			}
			return staticBodySchemaError(detail)
		}
		prefix = joinBodyPath(prefix, seg.key)
		if seg.idx >= 0 {
			itemBranches := expandSetSchemaBranches(next, defs)
			var items []*SchemaSpec
			for _, b := range itemBranches {
				if b.openArray {
					return nil
				}
				if b.items != nil {
					items = append(items, b.items)
				}
			}
			if len(items) == 0 {
				return staticBodySchemaError(fmt.Sprintf("body path %q is not an array at %s", rawPath, prefix))
			}
			prefix += fmt.Sprintf("[%d]", seg.idx)
			current = items
			continue
		}
		current = next
	}
	return nil
}

func expandSetSchemaBranches(nodes []*SchemaSpec, defs map[string]*SchemaSpec) []setSchemaBranch {
	var out []setSchemaBranch
	visitedNodes := map[*SchemaSpec]bool{}
	visitedRefs := map[string]bool{}
	var expand func(*SchemaSpec)
	expand = func(s *SchemaSpec) {
		if s == nil {
			out = append(out, setSchemaBranch{open: true, openArray: true})
			return
		}
		if visitedNodes[s] {
			return
		}
		visitedNodes[s] = true
		if ref := SchemaDefName(s.Ref); ref != "" {
			target := defs[ref]
			if target == nil {
				out = append(out, setSchemaBranch{open: true, openArray: true})
				return
			}
			if !visitedRefs[ref] {
				visitedRefs[ref] = true
				expand(target)
			}
			return
		}
		if len(s.AnyOf) > 0 || len(s.OneOf) > 0 {
			for _, alt := range s.AnyOf {
				expand(alt)
			}
			for _, alt := range s.OneOf {
				expand(alt)
			}
			return
		}
		if len(s.AllOf) > 0 {
			merged := collectAllOfSetBranch(s, defs)
			out = append(out, merged)
			return
		}
		out = append(out, leafSetBranch(s))
	}
	for _, n := range nodes {
		expand(n)
	}
	return out
}

func collectAllOfSetBranch(root *SchemaSpec, defs map[string]*SchemaSpec) setSchemaBranch {
	merged := setSchemaBranch{props: map[string]*SchemaSpec{}}
	hasConstraint := false
	hasObjectConstraint := false
	explicitOpen := false
	explicitClosed := false
	unresolvedRef := false
	visitedNodes := map[*SchemaSpec]bool{}
	visitedRefs := map[string]bool{}
	var walk func(*SchemaSpec)
	walk = func(s *SchemaSpec) {
		if s == nil || visitedNodes[s] {
			return
		}
		visitedNodes[s] = true
		if ref := SchemaDefName(s.Ref); ref != "" {
			target := defs[ref]
			if target == nil {
				explicitOpen = true
				unresolvedRef = true
				return
			}
			if !visitedRefs[ref] {
				visitedRefs[ref] = true
				walk(target)
			}
		}
		if s.Type == "object" {
			hasObjectConstraint = true
		}
		if s.Type == "array" {
			hasConstraint = true
			if s.Items != nil {
				if merged.items == nil {
					merged.items = s.Items
				}
			} else {
				merged.openArray = true
			}
		}
		if len(s.Properties) > 0 {
			hasConstraint = true
			hasObjectConstraint = true
			for k, v := range s.Properties {
				if merged.props[k] == nil {
					merged.props[k] = v
				}
			}
		}
		if len(s.PatternProperties) > 0 {
			hasConstraint = true
			hasObjectConstraint = true
			merged.patterns = append(merged.patterns, s.PatternProperties)
		}
		if s.AdditionalProperties != nil {
			hasObjectConstraint = true
			if s.AdditionalProperties.Schema != nil {
				hasConstraint = true
				if merged.additionalSchema == nil {
					merged.additionalSchema = s.AdditionalProperties.Schema
				}
			} else if s.AdditionalProperties.Allowed {
				explicitOpen = true
			} else {
				explicitClosed = true
			}
		}
		for _, child := range s.AllOf {
			walk(child)
		}
		for _, child := range s.AnyOf {
			walk(child)
		}
		for _, child := range s.OneOf {
			walk(child)
		}
	}
	walk(root)
	if explicitOpen || (!hasConstraint && !explicitClosed) {
		merged.open = true
	}
	if !hasObjectConstraint && !explicitClosed && (!hasConstraint || unresolvedRef) {
		merged.openArray = true
	}
	return merged
}

func leafSetBranch(s *SchemaSpec) setSchemaBranch {
	branch := setSchemaBranch{props: s.Properties}
	if len(s.PatternProperties) > 0 {
		branch.patterns = []map[string]*SchemaSpec{s.PatternProperties}
	}
	if s.AdditionalProperties != nil {
		branch.additionalSchema = s.AdditionalProperties.Schema
		branch.open = s.AdditionalProperties.Allowed && branch.additionalSchema == nil
		return branch
	}
	if s.Type == "array" {
		if s.Items != nil {
			return setSchemaBranch{items: s.Items}
		}
		return setSchemaBranch{openArray: true}
	}
	if len(s.Properties) > 0 || len(s.PatternProperties) > 0 {
		return branch
	}
	if s.Type == "" {
		return setSchemaBranch{open: true, openArray: true}
	}
	if s.Type == "object" {
		return setSchemaBranch{open: true}
	}
	return setSchemaBranch{}
}

func formatUnknownBodyFieldDetail(rawPath, prefix, key string, known []string) string {
	location := "at request body root"
	if prefix != "" {
		location = fmt.Sprintf("at %q", prefix)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "unknown body path %q: field %q does not exist %s", rawPath, key, location)
	if len(known) > 0 {
		shown := known
		suffix := ""
		if len(shown) > 5 {
			shown = shown[:5]
			suffix = ", ..."
		}
		fmt.Fprintf(&b, " (known: %s%s)", strings.Join(shown, ", "), suffix)
	}
	return b.String()
}
