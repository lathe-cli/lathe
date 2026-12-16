package graphql

import (
	"fmt"
	"maps"
	"path"
	"strings"

	"github.com/lathe-cli/lathe/internal/codegen/rawir"
	"github.com/vektah/gqlparser/v2/ast"
)

const defaultMaxSelectionDepth = 3

type selectionNode struct {
	children map[string]*selectionNode
}

func (n *selectionNode) addPath(parts []string) {
	cur := n
	for _, part := range parts {
		if part == "" {
			continue
		}
		if cur.children == nil {
			cur.children = map[string]*selectionNode{}
		}
		next := cur.children[part]
		if next == nil {
			next = &selectionNode{}
			cur.children[part] = next
		}
		cur = next
	}
}

func (g *generator) requiredSelectionTree(field *ast.FieldDefinition, output *rawir.RawOutputHints, explicit bool) (*selectionNode, error) {
	if !explicit || output == nil {
		return nil, nil
	}
	rootDef := g.schema.Types[field.Type.Name()]
	if rootDef == nil || rootDef.IsLeafType() {
		return nil, nil
	}
	tree := &selectionNode{}
	basePrefix := []string(nil)
	itemDef := rootDef
	if output.ListPath != "" {
		wantPrefix := "data." + field.Name + "."
		if strings.HasPrefix(output.ListPath, wantPrefix) {
			suffix := strings.TrimPrefix(output.ListPath, wantPrefix)
			parts := strings.Split(suffix, ".")
			if resolved, ok, err := g.resolveSelectionPath(rootDef, parts); err != nil {
				return nil, fmt.Errorf("list_path %q: %w", output.ListPath, err)
			} else if ok {
				tree.addPath(parts)
				basePrefix = parts
				itemDef = resolved
			}
		}
	}
	for _, col := range output.DefaultColumns {
		parts := strings.Split(col, ".")
		resolved, ok, err := g.resolveSelectionPath(itemDef, parts)
		if err != nil {
			return nil, fmt.Errorf("default_columns %q: %w", col, err)
		}
		if !ok {
			return nil, fmt.Errorf("default_columns %q does not exist on GraphQL type %q", col, itemDef.Name)
		}
		if !resolved.IsLeafType() {
			continue
		}
		full := append(append([]string(nil), basePrefix...), parts...)
		tree.addPath(full)
	}
	if len(tree.children) == 0 {
		return nil, nil
	}
	return tree, nil
}

func (g *generator) resolveSelectionPath(def *ast.Definition, parts []string) (*ast.Definition, bool, error) {
	cur := def
	for _, part := range parts {
		if cur == nil || cur.IsLeafType() {
			return nil, false, nil
		}
		f := cur.Fields.ForName(part)
		if f == nil {
			return nil, false, nil
		}
		if hasRequiredArgs(f) {
			return nil, false, fmt.Errorf("field %s.%s requires arguments and cannot be auto-selected", cur.Name, f.Name)
		}
		pruned, err := g.pruned(cur.Name, f.Name)
		if err != nil {
			return nil, false, err
		}
		if pruned {
			return nil, false, fmt.Errorf("field %s.%s is pruned by graphql.selection.prune", cur.Name, f.Name)
		}
		cur = g.schema.Types[f.Type.Name()]
	}
	return cur, cur != nil, nil
}

func (g *generator) selectionSet(typeName string, depth int, onPath map[string]bool, required *selectionNode) (string, error) {
	def := g.schema.Types[typeName]
	if def == nil {
		return "", fmt.Errorf("unknown type %q", typeName)
	}
	if def.IsLeafType() {
		return "", nil
	}
	if def.Kind == ast.Union {
		return "{ __typename }", nil
	}
	var fields []string
	for _, f := range def.Fields {
		pruned, err := g.pruned(def.Name, f.Name)
		if err != nil {
			return "", err
		}
		if strings.HasPrefix(f.Name, "__") || hasRequiredArgs(f) || pruned {
			continue
		}
		childName := f.Type.Name()
		child := g.schema.Types[childName]
		if child == nil {
			continue
		}
		var reqChild *selectionNode
		if required != nil {
			reqChild = required.children[f.Name]
		}
		if child.IsLeafType() {
			fields = append(fields, f.Name)
			continue
		}
		relayWrapper := isRelayWrapperField(def, f.Name)
		if !relayWrapper && reqChild == nil && depth >= g.selectionMaxDepth() {
			continue
		}
		if onPath[childName] {
			continue
		}
		next := maps.Clone(onPath)
		next[typeName] = true
		nextDepth := depth + 1
		if relayWrapper {
			nextDepth = depth
		}
		sub, err := g.selectionSet(childName, nextDepth, next, reqChild)
		if err != nil || sub == "" {
			continue
		}
		fields = append(fields, f.Name+" "+sub)
	}
	if len(fields) == 0 {
		return "", fmt.Errorf("type %q has no selectable fields within depth %d", typeName, g.selectionMaxDepth())
	}
	return "{ " + strings.Join(fields, " ") + " }", nil
}

func isRelayWrapperField(def *ast.Definition, fieldName string) bool {
	if def == nil {
		return false
	}
	switch fieldName {
	case "edges", "nodes", "pageInfo":
		return def.Fields.ForName("pageInfo") != nil || strings.HasSuffix(def.Name, "Connection") || (def.Fields.ForName("edges") != nil && def.Fields.ForName("nodes") != nil)
	case "node":
		return def.Fields.ForName("cursor") != nil || strings.HasSuffix(def.Name, "Edge")
	default:
		return false
	}
}

func (g *generator) selectionMaxDepth() int {
	if g.config.Selection != nil && g.config.Selection.MaxDepth != nil {
		return *g.config.Selection.MaxDepth
	}
	return defaultMaxSelectionDepth
}

func (g *generator) pruned(typeName string, fieldName string) (bool, error) {
	if g.config.Selection == nil {
		return false, nil
	}
	target := typeName + "." + fieldName
	for _, pattern := range g.config.Selection.Prune {
		matched, err := path.Match(pattern, target)
		if err != nil {
			return false, fmt.Errorf("invalid graphql.selection.prune pattern %q: %w", pattern, err)
		}
		if matched {
			return true, nil
		}
	}
	return false, nil
}

func hasRequiredArgs(f *ast.FieldDefinition) bool {
	for _, a := range f.Arguments {
		if a.Type.NonNull && a.DefaultValue == nil {
			return true
		}
	}
	return false
}
