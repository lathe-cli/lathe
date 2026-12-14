package document

import (
	"bytes"
	"fmt"
	"io"

	"github.com/lathe-cli/lathe/internal/diagnostic"
	"gopkg.in/yaml.v3"
)

type yamlReader struct {
	file     string
	active   map[*yaml.Node]bool
	budget   int
	exceeded bool
	diags    diagnostic.Collection
}

func readYAML(path string, data []byte) (*Node, diagnostic.Collection) {
	r := &yamlReader{file: path, active: map[*yaml.Node]bool{}, budget: max(10000, len(data)*10)}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	var root yaml.Node
	if err := decoder.Decode(&root); err != nil && err != io.EOF {
		r.diags.Add(diagnostic.Position{File: path}, "invalid YAML: %v", err)
		return nil, r.diags
	}
	n := r.node(&root)
	for {
		var next yaml.Node
		err := decoder.Decode(&next)
		if err == io.EOF {
			break
		}
		if err != nil {
			r.diags.Add(diagnostic.Position{File: path}, "invalid YAML: %v", err)
			break
		}
		if len(next.Content) != 0 && next.Content[0].Tag != "!!null" {
			r.diags.Add(r.position(next.Content[0]), "multiple YAML documents are not supported")
			break
		}
	}
	return n, r.diags
}

func (r *yamlReader) position(n *yaml.Node) diagnostic.Position {
	return diagnostic.Position{File: r.file, Line: n.Line, Column: n.Column}
}

func (r *yamlReader) node(n *yaml.Node) *Node {
	p := r.position(n)
	r.budget -= max(1, len(n.Value))
	if r.budget < 0 {
		if !r.exceeded {
			r.exceeded = true
			r.diags.Add(p, "YAML alias expansion exceeds the document budget")
		}
		return nil
	}
	if r.active[n] {
		r.diags.Add(p, "cyclic YAML alias")
		return nil
	}
	r.active[n] = true
	defer delete(r.active, n)
	out := &Node{Position: p}
	switch n.Kind {
	case yaml.DocumentNode:
		if len(n.Content) > 0 {
			return r.node(n.Content[0])
		}
	case yaml.AliasNode:
		return r.node(n.Alias)
	case yaml.MappingNode:
		fields := map[string]*Node{}
		var merges []*yaml.Node
		for i := 0; i < len(n.Content); i += 2 {
			key, value := n.Content[i], n.Content[i+1]
			r.budget -= len(key.Value)
			if key.Kind != yaml.ScalarNode {
				r.diags.Add(r.position(key), "object key must be a scalar")
				continue
			}
			if key.Tag == "!!merge" {
				if len(merges) != 0 {
					r.diags.Add(r.position(key), "duplicate YAML merge key")
				}
				merges = append(merges, value)
				continue
			}
			if _, exists := fields[key.Value]; exists {
				r.diags.Add(r.position(key), "duplicate object key %q", key.Value)
			}
			fields[key.Value] = r.node(value)
		}
		for _, merge := range merges {
			value := r.node(merge)
			items := []*Node{value}
			if value != nil && value.Items() != nil {
				items = value.Items()
			}
			for _, item := range items {
				if item.Fields() == nil {
					r.diags.Add(r.position(merge), "YAML merge requires an object or an array of objects")
					continue
				}
				for key, child := range item.Fields() {
					if _, exists := fields[key]; !exists {
						fields[key] = child
					}
				}
			}
		}
		out.Value = fields
	case yaml.SequenceNode:
		items := make([]*Node, len(n.Content))
		for i, child := range n.Content {
			items[i] = r.node(child)
		}
		out.Value = items
	case yaml.ScalarNode:
		if err := n.Decode(&out.Value); err != nil {
			r.diags.Add(p, "invalid YAML scalar: %v", err)
		}
	default:
		r.diags.Add(p, "unsupported YAML node %s", fmt.Sprint(n.Kind))
	}
	return out
}
