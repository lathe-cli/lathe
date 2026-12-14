package overlay

import (
	"fmt"
	"gopkg.in/yaml.v3"
)

func validateExplicitGroups(data []byte, mod Module) error {
	var fields struct {
		Commands map[string]map[string]any `yaml:"commands"`
	}
	if err := yaml.Unmarshal(data, &fields); err != nil {
		return err
	}
	for name, command := range fields.Commands {
		if _, set := command["group"]; set && mod.Commands[name].Group == "" {
			return fmt.Errorf("command %q group must not be empty", name)
		}
	}
	return nil
}
