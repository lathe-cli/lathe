package runtime

import (
	"maps"
	"net/url"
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
		if cur.Type == "" && len(cur.Properties) == 0 && cur.Items == nil && len(cur.AllOf) == 1 {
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
	if root == nil || len(defs) == 0 {
		return nil
	}
	out := map[string]*SchemaSpec{}
	visited := map[*SchemaSpec]bool{}
	var walk func(*SchemaSpec)
	walk = func(node *SchemaSpec) {
		if node == nil || visited[node] {
			return
		}
		visited[node] = true
		if node.Ref != "" {
			if name := SchemaDefName(node.Ref); name != "" {
				if target := defs[name]; target != nil {
					if _, exists := out[name]; !exists {
						out[name] = target
						walk(target)
					}
				}
			}
		}
		for _, name := range slices.Sorted(maps.Keys(node.Properties)) {
			walk(node.Properties[name])
		}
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
		return nil
	}
	return out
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
	if len(copied.Properties) > 0 {
		props := make(map[string]*SchemaSpec, len(copied.Properties))
		for k, v := range copied.Properties {
			props[k] = rewriteSchemaRefs(v, rename)
		}
		copied.Properties = props
	}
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

func MergeSchemaDefs(out map[string]*SchemaSpec, root *SchemaSpec, defs map[string]*SchemaSpec, renameFunc func(name string, attempt int) string) *SchemaSpec {
	if root == nil {
		return nil
	}
	if len(defs) == 0 && len(root.Defs) > 0 {
		defs = root.Defs
	}
	reachable := reachableSchemaDefs(root, defs)
	if len(reachable) == 0 {
		if len(root.Defs) > 0 {
			copied := *root
			copied.Defs = nil
			return &copied
		}
		return root
	}
	reserved := map[string]bool{}
	var toInsert []string
	var collisions []string
	for _, name := range slices.Sorted(maps.Keys(reachable)) {
		existing, ok := out[name]
		if !ok {
			reserved[name] = true
			toInsert = append(toInsert, name)
			continue
		}
		if EqualSchemaGraphs(existing, out, reachable[name], reachable) {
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
			if existing, taken := out[candidate]; taken {
				if EqualSchemaGraphs(existing, out, reachable[name], reachable) {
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
		out[target] = def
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
	return equalSchemaGraphNodes(a, aDefs, b, bDefs, map[[2]string]bool{})
}

func equalSchemaGraphNodes(a *SchemaSpec, aDefs map[string]*SchemaSpec, b *SchemaSpec, bDefs map[string]*SchemaSpec, seen map[[2]string]bool) bool {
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
		key := [2]string{aName, bName}
		if seen[key] {
			return true
		}
		seen[key] = true
		return equalSchemaGraphNodes(aTarget, aDefs, bTarget, bDefs, seen)
	}
	if a.Ref != b.Ref || a.Type != b.Type || a.Format != b.Format || a.Nullable != b.Nullable || a.Description != b.Description {
		return false
	}
	if !slices.Equal(a.Enum, b.Enum) || !slices.Equal(a.Required, b.Required) {
		return false
	}
	if len(a.Properties) != len(b.Properties) {
		return false
	}
	for k, av := range a.Properties {
		bv, ok := b.Properties[k]
		if !ok || !equalSchemaGraphNodes(av, aDefs, bv, bDefs, seen) {
			return false
		}
	}
	if !equalSchemaGraphNodes(a.Items, aDefs, b.Items, bDefs, seen) {
		return false
	}
	if !equalSchemaGraphSlices(a.AnyOf, aDefs, b.AnyOf, bDefs, seen) ||
		!equalSchemaGraphSlices(a.OneOf, aDefs, b.OneOf, bDefs, seen) ||
		!equalSchemaGraphSlices(a.AllOf, aDefs, b.AllOf, bDefs, seen) {
		return false
	}
	if (a.AdditionalProperties == nil) != (b.AdditionalProperties == nil) {
		return false
	}
	if a.AdditionalProperties != nil {
		if a.AdditionalProperties.Allowed != b.AdditionalProperties.Allowed {
			return false
		}
		if !equalSchemaGraphNodes(a.AdditionalProperties.Schema, aDefs, b.AdditionalProperties.Schema, bDefs, seen) {
			return false
		}
	}
	return true
}

func equalSchemaGraphSlices(a []*SchemaSpec, aDefs map[string]*SchemaSpec, b []*SchemaSpec, bDefs map[string]*SchemaSpec, seen map[[2]string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !equalSchemaGraphNodes(a[i], aDefs, b[i], bDefs, seen) {
			return false
		}
	}
	return true
}
