package document

import (
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/lathe-cli/lathe/internal/diagnostic"
)

type Node struct {
	Position diagnostic.Position
	Value    any
	yamlText *string
}

func (n *Node) Fields() map[string]*Node {
	if n == nil {
		return nil
	}
	fields, _ := n.Value.(map[string]*Node)
	return fields
}

func (n *Node) Items() []*Node {
	if n == nil {
		return nil
	}
	items, _ := n.Value.([]*Node)
	return items
}

func (n *Node) Get(path ...string) *Node {
	for _, key := range path {
		n = n.Fields()[key]
	}
	return n
}

func (n *Node) Text() string {
	if n == nil {
		return ""
	}
	if n.yamlText != nil {
		return *n.yamlText
	}
	value, _ := n.Value.(string)
	return value
}

func (n *Node) Null() bool {
	return n == nil || n.Value == nil
}

func (n *Node) WithFields(fields map[string]*Node) *Node {
	return &Node{Position: n.Position, Value: fields}
}

func (n *Node) MarshalJSON() ([]byte, error) {
	return json.Marshal(n.Value)
}

func Read(path string, data []byte) (*Node, diagnostic.Collection) {
	if ext := strings.ToLower(filepath.Ext(path)); ext == ".yaml" || ext == ".yml" {
		return readYAML(path, data)
	}
	return readJSON(path, data)
}
