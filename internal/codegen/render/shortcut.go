package render

import (
	"encoding/json"
	"fmt"

	"gopkg.in/yaml.v3"
)

func shortcutBody(node yaml.Node) (json.RawMessage, error) {
	if node.Kind == 0 {
		return nil, nil
	}
	if node.Kind != yaml.MappingNode || len(node.Content) == 0 {
		return nil, fmt.Errorf("body must be a nonempty object")
	}
	if err := validateJSONNode(&node); err != nil {
		return nil, err
	}
	var value map[string]any
	if err := node.Decode(&value); err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

func validateJSONNode(node *yaml.Node) error {
	switch node.ShortTag() {
	case "!!map", "!!seq", "!!str", "!!null", "!!bool", "!!int", "!!float":
	default:
		return fmt.Errorf("use JSON values in shortcut body at line %d", node.Line)
	}
	if node.Kind == yaml.AliasNode {
		return fmt.Errorf("shortcut body cannot contain YAML aliases")
	}
	for i, child := range node.Content {
		if node.Kind == yaml.MappingNode && i%2 == 0 && child.ShortTag() != "!!str" {
			return fmt.Errorf("shortcut body keys must be strings")
		}
		if err := validateJSONNode(child); err != nil {
			return err
		}
	}
	return nil
}
