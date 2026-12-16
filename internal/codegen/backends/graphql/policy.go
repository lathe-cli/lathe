package graphql

import (
	"fmt"
	"maps"
	"path"
	"sort"
	"strings"

	"github.com/lathe-cli/lathe/internal/codegen/rawir"
	"github.com/lathe-cli/lathe/pkg/runtime"
	"github.com/vektah/gqlparser/v2/ast"
)

const maxDerivedColumns = 6

func (g *generator) groupFor(fieldName string) (string, error) {
	var group string
	for _, rule := range g.config.Groups {
		matched, err := matchAny(rule.Match, fieldName)
		if err != nil {
			return "", err
		}
		if matched {
			if group != "" {
				return "", fmt.Errorf("operation %q matches multiple graphql.groups rules", fieldName)
			}
			group = rule.Group
		}
	}
	if group != "" {
		return group, nil
	}
	return g.module, nil
}

func (g *generator) resolveOutputPolicy(field *ast.FieldDefinition) (*rawir.RawOutputHints, bool, error) {
	fieldName := field.Name
	var output *rawir.RawOutputHints
	for _, rule := range g.config.Output {
		matched, err := matchAny(rule.Match, fieldName)
		if err != nil {
			return nil, false, err
		}
		if matched {
			if output != nil {
				return nil, false, fmt.Errorf("operation %q matches multiple graphql.output rules", fieldName)
			}
			output = &rawir.RawOutputHints{
				ListPath:       rule.ListPath,
				DefaultColumns: append([]string(nil), rule.DefaultColumns...),
			}
		}
	}
	return output, output != nil, nil
}

func (g *generator) finalizeOutput(field *ast.FieldDefinition, output *rawir.RawOutputHints, explicit bool) (*rawir.RawOutputHints, error) {
	if output == nil {
		output = &rawir.RawOutputHints{}
	}
	output.ErrorPath = "errors"
	rootDef := g.schema.Types[field.Type.Name()]
	var itemDef *ast.Definition
	colPrefix := ""
	if output.ListPath == "" && rootDef != nil && !rootDef.IsLeafType() {
		if field.Type.Elem != nil {
			output.ListPath = "data." + field.Name
			itemDef = rootDef
		} else if rootDef.Kind == ast.Object || rootDef.Kind == ast.Interface {
			if nodesField := rootDef.Fields.ForName("nodes"); nodesField != nil && nodesField.Type.Elem != nil && !hasRequiredArgs(nodesField) {
				if pruned, err := g.pruned(rootDef.Name, "nodes"); err != nil {
					return nil, err
				} else if !pruned {
					output.ListPath = "data." + field.Name + ".nodes"
					itemDef = g.schema.Types[nodesField.Type.Name()]
				}
			}
			if output.ListPath == "" {
				if edgesField := rootDef.Fields.ForName("edges"); edgesField != nil && edgesField.Type.Elem != nil && !hasRequiredArgs(edgesField) {
					if pruned, err := g.pruned(rootDef.Name, "edges"); err != nil {
						return nil, err
					} else if !pruned {
						output.ListPath = "data." + field.Name + ".edges"
						edgeDef := g.schema.Types[edgesField.Type.Name()]
						if edgeDef != nil {
							if nodeField := edgeDef.Fields.ForName("node"); nodeField != nil && !hasRequiredArgs(nodeField) {
								if npruned, err := g.pruned(edgeDef.Name, "node"); err != nil {
									return nil, err
								} else if !npruned {
									itemDef = g.schema.Types[nodeField.Type.Name()]
									colPrefix = "node."
								}
							}
							if itemDef == nil {
								itemDef = edgeDef
							}
						}
					}
				}
			}
			if output.ListPath == "" {
				output.ResultPath = "data." + field.Name
				itemDef = rootDef
			}
		}
	} else if output.ListPath != "" {
		wantRoot := "data." + field.Name
		wantPrefix := wantRoot + "."
		if output.ListPath == wantRoot {
			itemDef = rootDef
		} else if strings.HasPrefix(output.ListPath, wantPrefix) {
			if rootDef == nil || rootDef.IsLeafType() {
				return nil, fmt.Errorf("list_path %q cannot traverse leaf GraphQL return type %q", output.ListPath, field.Type.Name())
			}
			suffix := strings.TrimPrefix(output.ListPath, wantPrefix)
			resolved, ok, err := g.resolveSelectionPath(rootDef, strings.Split(suffix, "."))
			if err != nil {
				return nil, fmt.Errorf("list_path %q: %w", output.ListPath, err)
			}
			if !ok {
				return nil, fmt.Errorf("list_path %q does not exist on GraphQL type %q", output.ListPath, rootDef.Name)
			}
			itemDef = resolved
			if strings.HasSuffix(suffix, "edges") && itemDef != nil {
				if nodeField := itemDef.Fields.ForName("node"); nodeField != nil && !hasRequiredArgs(nodeField) {
					if npruned, err := g.pruned(itemDef.Name, "node"); err != nil {
						return nil, err
					} else if !npruned {
						itemDef = g.schema.Types[nodeField.Type.Name()]
						colPrefix = "node."
					}
				}
			}
		} else {
			return nil, fmt.Errorf("list_path %q must equal %q or start with %q", output.ListPath, wantRoot, wantPrefix)
		}
	}
	if len(output.DefaultColumns) == 0 && itemDef != nil {
		output.DefaultColumns = g.deriveDefaultColumns(itemDef, colPrefix)
	}
	if output.ListPath != "" {
		pagination, err := g.relayPaginationFor(field, output.ListPath)
		if err != nil {
			return nil, err
		}
		output.Pagination = pagination
	}
	return output, nil
}

func (g *generator) deriveDefaultColumns(itemDef *ast.Definition, colPrefix string) []string {
	if itemDef == nil || itemDef.IsLeafType() {
		return nil
	}
	paths := map[string]bool{}
	g.collectSelectableScalarPaths(itemDef, "", 1, 2, map[string]bool{itemDef.Name: true}, paths)
	if len(paths) == 0 {
		return nil
	}
	picked := []string{}
	seen := map[string]bool{}
	for _, p := range runtime.PreferredColumns() {
		if paths[p] && !seen[p] {
			picked = append(picked, colPrefix+p)
			seen[p] = true
			if len(picked) >= maxDerivedColumns {
				return picked
			}
		}
	}
	var rest []string
	for p := range paths {
		if seen[p] || strings.Contains(p, ".") {
			continue
		}
		rest = append(rest, p)
	}
	sort.Strings(rest)
	for _, p := range rest {
		picked = append(picked, colPrefix+p)
		if len(picked) >= maxDerivedColumns {
			break
		}
	}
	return picked
}

func (g *generator) collectSelectableScalarPaths(def *ast.Definition, prefix string, depth int, maxDepth int, onPath map[string]bool, out map[string]bool) {
	if def == nil || def.IsLeafType() {
		return
	}
	for _, f := range def.Fields {
		if strings.HasPrefix(f.Name, "__") || hasRequiredArgs(f) {
			continue
		}
		pruned, err := g.pruned(def.Name, f.Name)
		if err != nil || pruned {
			continue
		}
		child := g.schema.Types[f.Type.Name()]
		if child == nil {
			continue
		}
		col := f.Name
		if prefix != "" {
			col = prefix + "." + f.Name
		}
		if child.IsLeafType() {
			if f.Type.Elem == nil {
				out[col] = true
			}
			continue
		}
		if f.Type.Elem != nil || depth >= maxDepth || depth >= g.selectionMaxDepth() || onPath[child.Name] {
			continue
		}
		next := maps.Clone(onPath)
		next[child.Name] = true
		g.collectSelectableScalarPaths(child, col, depth+1, maxDepth, next, out)
	}
}

func (g *generator) relayPaginationFor(field *ast.FieldDefinition, listPath string) (*rawir.RawPaginationHint, error) {
	if listPath == "" {
		return nil, nil
	}
	wantPrefix := "data." + field.Name + "."
	if listPath != wantPrefix+"nodes" && listPath != wantPrefix+"edges" {
		return nil, nil
	}
	if field.Arguments.ForName("after") == nil {
		return nil, nil
	}
	connection := g.schema.Types[field.Type.Name()]
	if connection == nil {
		return nil, nil
	}
	pruned, err := g.pruned(connection.Name, "pageInfo")
	if err != nil || pruned {
		return nil, err
	}
	pageInfoField := connection.Fields.ForName("pageInfo")
	if pageInfoField == nil {
		return nil, nil
	}
	pageInfo := g.schema.Types[pageInfoField.Type.Name()]
	if pageInfo == nil {
		return nil, nil
	}
	for _, fieldName := range []string{"endCursor", "hasNextPage"} {
		pruned, err := g.pruned(pageInfo.Name, fieldName)
		if err != nil || pruned || pageInfo.Fields.ForName(fieldName) == nil {
			return nil, err
		}
	}
	limitParam := ""
	if field.Arguments.ForName("first") != nil {
		limitParam = "variables.first"
	}
	return &rawir.RawPaginationHint{
		Strategy:   "body-cursor",
		TokenParam: "variables.after",
		TokenField: wantPrefix + "pageInfo.endCursor",
		LimitParam: limitParam,
	}, nil
}

func matchAny(patterns []string, name string) (bool, error) {
	for _, p := range patterns {
		ok, err := path.Match(p, name)
		if err != nil {
			return false, fmt.Errorf("invalid expose pattern %q: %w", p, err)
		}
		if ok {
			return true, nil
		}
	}
	return false, nil
}
