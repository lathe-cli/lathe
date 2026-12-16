package runtime

import (
	"maps"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
)

const SchemaDefRefPrefix = "#/$defs/"

func SchemaDefRef(name string) string {
	escaped := strings.NewReplacer("~", "~0", "/", "~1").Replace(name)
	return SchemaDefRefPrefix + url.PathEscape(escaped)
}

func SchemaDefName(ref string) string {
	ref = strings.TrimSpace(ref)
	var raw string
	switch {
	case strings.HasPrefix(ref, SchemaDefRefPrefix):
		raw = strings.TrimPrefix(ref, SchemaDefRefPrefix)
	case strings.HasPrefix(ref, "#/components/schemas/"):
		raw = strings.TrimPrefix(ref, "#/components/schemas/")
	default:
		return ""
	}
	if unescaped, err := url.PathUnescape(raw); err == nil {
		raw = unescaped
	}
	return strings.NewReplacer("~1", "/", "~0", "~").Replace(raw)
}

func ResolveSchema(s *SchemaSpec, defs map[string]*SchemaSpec) *SchemaSpec {
	return resolveSchema(s, defs)
}

func resolveSchema(s *SchemaSpec, defs map[string]*SchemaSpec) *SchemaSpec {
	if s == nil {
		return nil
	}
	if len(s.Defs) > 0 && len(defs) == 0 {
		defs = s.Defs
	}
	nullable := s.Nullable
	description := s.Description
	cur := s
	seen := map[string]bool{}
	for cur != nil {
		if cur.Ref != "" {
			name := SchemaDefName(cur.Ref)
			if name == "" || seen[name] {
				break
			}
			target := defs[name]
			if target == nil {
				break
			}
			seen[name] = true
			nullable = nullable || cur.Nullable
			if description == "" {
				description = cur.Description
			}
			cur = target
			continue
		}
		if cur.Type == "" && len(cur.Properties) == 0 && len(cur.PatternProperties) == 0 && cur.Not == nil && cur.Items == nil && len(cur.AllOf) == 1 {
			nullable = nullable || cur.Nullable
			if description == "" {
				description = cur.Description
			}
			cur = cur.AllOf[0]
			continue
		}
		break
	}
	if cur == nil {
		return nil
	}
	if cur == s {
		return cur
	}
	copied := *cur
	copied.Nullable = copied.Nullable || nullable
	if description != "" {
		copied.Description = description
	}
	return &copied
}

func matchingSchemaProperties(s *SchemaSpec, key string) []*SchemaSpec {
	var matches []*SchemaSpec
	if prop := s.Properties[key]; prop != nil {
		matches = append(matches, prop)
	}
	return appendMatchingPatterns(matches, s.PatternProperties, key)
}

func appendMatchingPatterns(matches []*SchemaSpec, patterns map[string]*SchemaSpec, key string) []*SchemaSpec {
	for _, pattern := range slices.Sorted(maps.Keys(patterns)) {
		if matched, _ := regexp.MatchString(pattern, key); matched && patterns[pattern] != nil {
			matches = append(matches, patterns[pattern])
		}
	}
	return matches
}

func resolveArraySchema(s *SchemaSpec, defs map[string]*SchemaSpec) (*SchemaSpec, bool) {
	resolved := resolveSchema(s, defs)
	if resolved == nil {
		return nil, false
	}
	if resolved.Type == "array" && resolved.Items != nil {
		return resolved.Items, true
	}
	if resolved.Type == "" && len(resolved.AnyOf) == 2 {
		for _, branch := range resolved.AnyOf {
			b := resolveSchema(branch, defs)
			if b != nil && b.Type == "array" && b.Items != nil {
				return b.Items, true
			}
		}
	}
	return nil, false
}

func reachableSchemaDefs(root *SchemaSpec, defs map[string]*SchemaSpec) map[string]*SchemaSpec {
	out, _ := reachableSchemaDefsFiltered(root, defs, nil)
	return out
}

func reachableSchemaDefsFiltered(root *SchemaSpec, defs map[string]*SchemaSpec, skip map[string]bool) (map[string]*SchemaSpec, bool) {
	if root == nil || len(defs) == 0 {
		return nil, false
	}
	out := map[string]*SchemaSpec{}
	visited := map[*SchemaSpec]bool{}
	hasDangling := false
	var walk func(*SchemaSpec)
	walk = func(node *SchemaSpec) {
		if node == nil || visited[node] {
			return
		}
		visited[node] = true
		if node.Ref != "" {
			if name := SchemaDefName(node.Ref); name != "" {
				if skip[name] {
					return
				}
				if target := defs[name]; target != nil {
					if _, exists := out[name]; !exists {
						out[name] = target
						walk(target)
					}
				} else {
					hasDangling = true
				}
			}
		}
		for _, prop := range node.Properties {
			walk(prop)
		}
		for _, prop := range node.PatternProperties {
			walk(prop)
		}
		walk(node.Not)
		walk(node.Items)
		for _, branch := range node.AnyOf {
			walk(branch)
		}
		for _, branch := range node.OneOf {
			walk(branch)
		}
		for _, branch := range node.AllOf {
			walk(branch)
		}
		if node.AdditionalProperties != nil {
			walk(node.AdditionalProperties.Schema)
		}
	}
	walk(root)
	if len(out) == 0 {
		return nil, hasDangling
	}
	return out, hasDangling
}

func attachReachableDefs(root *SchemaSpec, defs map[string]*SchemaSpec) *SchemaSpec {
	if root == nil {
		return nil
	}
	merged := defs
	if len(root.Defs) > 0 {
		if len(merged) == 0 {
			merged = root.Defs
		} else {
			combined := maps.Clone(merged)
			maps.Copy(combined, root.Defs)
			merged = combined
		}
	}
	reachable := reachableSchemaDefs(root, merged)
	if len(reachable) == 0 {
		return root
	}
	copied := *root
	copied.Defs = reachable
	return &copied
}

func attachInstanceDefs(root *SchemaSpec, defs map[string]*SchemaSpec, instance any) *SchemaSpec {
	if root == nil {
		return nil
	}
	merged := defs
	if len(root.Defs) > 0 {
		if len(merged) == 0 {
			merged = root.Defs
		} else {
			combined := maps.Clone(merged)
			maps.Copy(combined, root.Defs)
			merged = combined
		}
	}
	if len(merged) == 0 {
		return root
	}
	active := map[string]*SchemaSpec{}
	var walk func(seeds []*SchemaSpec, val any)
	walk = func(seeds []*SchemaSpec, val any) {
		seenHere := map[*SchemaSpec]bool{}
		expanded := make([]*SchemaSpec, 0, len(seeds))
		queue := append([]*SchemaSpec(nil), seeds...)
		for i := 0; i < len(queue); i++ {
			node := queue[i]
			if node == nil || seenHere[node] {
				continue
			}
			seenHere[node] = true
			expanded = append(expanded, node)
			if node.Ref != "" {
				if name := SchemaDefName(node.Ref); name != "" {
					if target := merged[name]; target != nil {
						active[name] = target
						queue = append(queue, target)
					}
				}
			}
			queue = append(queue, node.AnyOf...)
			queue = append(queue, node.OneOf...)
			queue = append(queue, node.AllOf...)
		}
		if m, ok := val.(map[string]any); ok {
			for k, childVal := range m {
				var childSeeds []*SchemaSpec
				for _, n := range expanded {
					if prop, hasProp := n.Properties[k]; hasProp {
						if prop != nil {
							childSeeds = append(childSeeds, prop)
						}
					} else if n.AdditionalProperties != nil && n.AdditionalProperties.Schema != nil {
						childSeeds = append(childSeeds, n.AdditionalProperties.Schema)
					}
				}
				if len(childSeeds) > 0 {
					walk(childSeeds, childVal)
				}
			}
		}
		if arr, ok := val.([]any); ok && len(arr) > 0 {
			var itemSeeds []*SchemaSpec
			for _, n := range expanded {
				if n.Items != nil {
					itemSeeds = append(itemSeeds, n.Items)
				}
			}
			if len(itemSeeds) > 0 {
				for _, elemVal := range arr {
					walk(itemSeeds, elemVal)
				}
			}
		}
	}
	walk([]*SchemaSpec{root}, instance)
	if len(active) == 0 {
		if len(root.Defs) == 0 {
			return root
		}
		copied := *root
		copied.Defs = nil
		return &copied
	}
	copied := *root
	copied.Defs = active
	return &copied
}

func rewriteSchemaRefs(node *SchemaSpec, rename map[string]string) *SchemaSpec {
	if node == nil || len(rename) == 0 {
		return node
	}
	copied := *node
	if copied.Ref != "" {
		if name := SchemaDefName(copied.Ref); name != "" {
			if next, ok := rename[name]; ok {
				copied.Ref = SchemaDefRef(next)
			}
		}
	}
	rewriteProperties := func(src map[string]*SchemaSpec) map[string]*SchemaSpec {
		props := maps.Clone(src)
		for k, v := range src {
			props[k] = rewriteSchemaRefs(v, rename)
		}
		return props
	}
	copied.Properties = rewriteProperties(node.Properties)
	copied.PatternProperties = rewriteProperties(node.PatternProperties)
	copied.Not = rewriteSchemaRefs(node.Not, rename)
	if copied.Items != nil {
		copied.Items = rewriteSchemaRefs(copied.Items, rename)
	}
	if len(copied.AnyOf) > 0 {
		out := make([]*SchemaSpec, len(copied.AnyOf))
		for i, v := range copied.AnyOf {
			out[i] = rewriteSchemaRefs(v, rename)
		}
		copied.AnyOf = out
	}
	if len(copied.OneOf) > 0 {
		out := make([]*SchemaSpec, len(copied.OneOf))
		for i, v := range copied.OneOf {
			out[i] = rewriteSchemaRefs(v, rename)
		}
		copied.OneOf = out
	}
	if len(copied.AllOf) > 0 {
		out := make([]*SchemaSpec, len(copied.AllOf))
		for i, v := range copied.AllOf {
			out[i] = rewriteSchemaRefs(v, rename)
		}
		copied.AllOf = out
	}
	if copied.AdditionalProperties != nil && copied.AdditionalProperties.Schema != nil {
		ap := *copied.AdditionalProperties
		ap.Schema = rewriteSchemaRefs(ap.Schema, rename)
		copied.AdditionalProperties = &ap
	}
	copied.Defs = nil
	return &copied
}

type schemaDefMerger struct {
	out            map[string]*SchemaSpec
	verifiedDirect map[uintptr]map[string]bool
}

func newSchemaDefMerger(out map[string]*SchemaSpec) *schemaDefMerger {
	return &schemaDefMerger{
		out:            out,
		verifiedDirect: map[uintptr]map[string]bool{},
	}
}

func MergeSchemaDefs(out map[string]*SchemaSpec, root *SchemaSpec, defs map[string]*SchemaSpec, renameFunc func(name string, attempt int) string) *SchemaSpec {
	return newSchemaDefMerger(out).merge(root, defs, renameFunc)
}

func (m *schemaDefMerger) merge(root *SchemaSpec, defs map[string]*SchemaSpec, renameFunc func(name string, attempt int) string) *SchemaSpec {
	if root == nil {
		return nil
	}
	if len(defs) == 0 && len(root.Defs) > 0 {
		defs = root.Defs
	}
	var defsPtr uintptr
	if len(defs) > 0 {
		defsPtr = reflect.ValueOf(defs).Pointer()
	}
	skip := m.verifiedDirect[defsPtr]
	reachable, hasDangling := reachableSchemaDefsFiltered(root, defs, skip)
	if len(reachable) == 0 {
		if len(root.Defs) > 0 {
			copied := *root
			copied.Defs = nil
			return &copied
		}
		return root
	}
	verifiedEqual := map[[2]string]bool{}
	defsEqual := func(outName, reachName string) bool {
		pair := [2]string{outName, reachName}
		if verifiedEqual[pair] {
			return true
		}
		trial := map[[2]string]bool{}
		if !equalSchemaGraphNodesMemo(m.out[outName], m.out, reachable[reachName], defs, trial, verifiedEqual, skip) {
			return false
		}
		for k := range trial {
			verifiedEqual[k] = true
		}
		verifiedEqual[pair] = true
		return true
	}
	reserved := map[string]bool{}
	var toInsert []string
	var collisions []string
	for _, name := range slices.Sorted(maps.Keys(reachable)) {
		if _, ok := m.out[name]; !ok {
			reserved[name] = true
			toInsert = append(toInsert, name)
			continue
		}
		if defsEqual(name, name) {
			reserved[name] = true
			continue
		}
		collisions = append(collisions, name)
	}
	rename := map[string]string{}
	for _, name := range collisions {
		for attempt := 1; ; attempt++ {
			candidate := renameFunc(name, attempt)
			if candidate == "" || reserved[candidate] {
				continue
			}
			if _, taken := m.out[candidate]; taken {
				if defsEqual(candidate, name) {
					rename[name] = candidate
					reserved[candidate] = true
					break
				}
				continue
			}
			rename[name] = candidate
			reserved[candidate] = true
			toInsert = append(toInsert, name)
			break
		}
	}
	for _, name := range toInsert {
		target := name
		if renamed, ok := rename[name]; ok {
			target = renamed
		}
		def := reachable[name]
		if len(rename) > 0 {
			def = rewriteSchemaRefs(def, rename)
		} else if len(def.Defs) > 0 {
			copied := *def
			copied.Defs = nil
			def = &copied
		}
		m.out[target] = def
	}
	if defsPtr != 0 && len(rename) == 0 && !hasDangling {
		if skip == nil {
			skip = make(map[string]bool, len(reachable))
			m.verifiedDirect[defsPtr] = skip
		}
		for name := range reachable {
			skip[name] = true
		}
	}
	if len(rename) > 0 {
		return rewriteSchemaRefs(root, rename)
	}
	if len(root.Defs) > 0 {
		copied := *root
		copied.Defs = nil
		return &copied
	}
	return root
}

func EqualSchemaGraphs(a *SchemaSpec, aDefs map[string]*SchemaSpec, b *SchemaSpec, bDefs map[string]*SchemaSpec) bool {
	return equalSchemaGraphNodesMemo(a, aDefs, b, bDefs, map[[2]string]bool{}, nil, nil)
}

func equalSchemaGraphNodesMemo(a *SchemaSpec, aDefs map[string]*SchemaSpec, b *SchemaSpec, bDefs map[string]*SchemaSpec, seen map[[2]string]bool, verified map[[2]string]bool, directSame map[string]bool) bool {
	if a == nil || b == nil {
		return a == b
	}
	if len(a.Defs) > 0 && len(aDefs) == 0 {
		aDefs = a.Defs
	}
	if len(b.Defs) > 0 && len(bDefs) == 0 {
		bDefs = b.Defs
	}
	aName := SchemaDefName(a.Ref)
	bName := SchemaDefName(b.Ref)
	aTarget := aDefs[aName]
	bTarget := bDefs[bName]
	if aName != "" && aTarget != nil && bName != "" && bTarget != nil {
		if a.Nullable != b.Nullable || a.Description != b.Description {
			return false
		}
		if aName == bName && directSame[aName] {
			return true
		}
		key := [2]string{aName, bName}
		if verified[key] || seen[key] {
			return true
		}
		seen[key] = true
		return equalSchemaGraphNodesMemo(aTarget, aDefs, bTarget, bDefs, seen, verified, directSame)
	}
	if a.Ref != b.Ref || a.Type != b.Type || a.Format != b.Format || a.Nullable != b.Nullable || a.Description != b.Description {
		return false
	}
	if !slices.Equal(a.Enum, b.Enum) || !slices.Equal(a.Required, b.Required) {
		return false
	}
	equalChild := func(av, bv *SchemaSpec) bool {
		return equalSchemaGraphNodesMemo(av, aDefs, bv, bDefs, seen, verified, directSame)
	}
	if !maps.EqualFunc(a.Properties, b.Properties, equalChild) ||
		!maps.EqualFunc(a.PatternProperties, b.PatternProperties, equalChild) ||
		!equalChild(a.Not, b.Not) || !equalChild(a.Items, b.Items) {
		return false
	}
	if !equalSchemaGraphSlicesMemo(a.AnyOf, aDefs, b.AnyOf, bDefs, seen, verified, directSame) ||
		!equalSchemaGraphSlicesMemo(a.OneOf, aDefs, b.OneOf, bDefs, seen, verified, directSame) ||
		!equalSchemaGraphSlicesMemo(a.AllOf, aDefs, b.AllOf, bDefs, seen, verified, directSame) {
		return false
	}
	if (a.AdditionalProperties == nil) != (b.AdditionalProperties == nil) {
		return false
	}
	if a.AdditionalProperties != nil {
		if a.AdditionalProperties.Allowed != b.AdditionalProperties.Allowed {
			return false
		}
		if !equalSchemaGraphNodesMemo(a.AdditionalProperties.Schema, aDefs, b.AdditionalProperties.Schema, bDefs, seen, verified, directSame) {
			return false
		}
	}
	return true
}

func equalSchemaGraphSlicesMemo(a []*SchemaSpec, aDefs map[string]*SchemaSpec, b []*SchemaSpec, bDefs map[string]*SchemaSpec, seen map[[2]string]bool, verified map[[2]string]bool, directSame map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !equalSchemaGraphNodesMemo(a[i], aDefs, b[i], bDefs, seen, verified, directSame) {
			return false
		}
	}
	return true
}
