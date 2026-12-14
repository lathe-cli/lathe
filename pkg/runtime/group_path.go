package runtime

import (
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"
)

const commandGroupAnnotation = "lathe.group.path"
const resourceNamespaceAnnotation = "lathe.resource.namespace"

func ValidateGroupPath(group string) error {
	for _, segment := range strings.Split(group, "/") {
		if segment == "" || segment == "." || segment == ".." || strings.HasPrefix(segment, "-") {
			return fmt.Errorf("invalid group path %q: each segment must be a command name", group)
		}
		for _, r := range segment {
			if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-' {
				continue
			}
			return fmt.Errorf("invalid group path %q: segments accept only letters, digits, dots, underscores, and hyphens", group)
		}
	}
	return nil
}

func (spec CommandSpec) GroupSegments() []string {
	if len(spec.GroupPath) > 0 {
		return append([]string(nil), spec.GroupPath...)
	}
	if strings.Contains(spec.Group, "/") {
		return strings.Split(strings.ToLower(spec.Group), "/")
	}
	fields := strings.Fields(strings.ToLower(spec.Group))
	if len(fields) == 0 {
		return nil
	}
	return fields[:1]
}

func ValidateCommandGroups(specs []CommandSpec, reserved []string) error {
	groups := map[string]string{}
	leaves := map[string]int{}
	blocked := map[string]bool{}
	for _, name := range reserved {
		blocked[strings.ToLower(name)] = true
	}
	for _, spec := range specs {
		for _, shortcut := range spec.Shortcuts {
			if shortcut.Scope == "" {
				blocked[strings.ToLower(shortcut.Use)] = true
			}
		}
	}
	for _, spec := range specs {
		if (len(spec.GroupPath) == 0 || len(spec.GroupPath) > 1) && strings.Contains(spec.Group, "/") {
			if err := ValidateGroupPath(spec.Group); err != nil {
				return err
			}
		}
		segments := spec.GroupSegments()
		if len(spec.GroupPath) > 1 && !slices.Equal(spec.GroupPath, strings.Split(strings.ToLower(spec.Group), "/")) {
			return fmt.Errorf("group path does not match group %q", spec.Group)
		}
		if len(segments) == 0 {
			return fmt.Errorf("command %q has empty generated path", spec.Use)
		}
		if len(spec.GroupPath) == 0 && !strings.Contains(spec.Group, "/") && (segments[0] == "." || segments[0] == ".." || strings.HasPrefix(segments[0], "-")) {
			return ValidateGroupPath(segments[0])
		}
		if len(spec.GroupPath) == 1 {
			fields := strings.Fields(strings.ToLower(spec.Group))
			if len(fields) == 0 || fields[0] != segments[0] {
				return fmt.Errorf("group path does not match group %q", spec.Group)
			}
		}

		rawSegments := strings.Split(spec.Group, "/")
		for i, segment := range segments {
			path := strings.Join(segments[:i+1], " ")
			raw := spec.Group
			if len(segments) > 1 {
				raw = strings.Join(rawSegments[:i+1], "/")
			}
			if previous, ok := groups[path]; ok && previous != raw {
				return fmt.Errorf("group %q conflicts with group %q at generated path %q (command names and aliases must be unique)", raw, previous, path)
			}
			if len(segments) > 1 && (reservedGroupCommand(segment) || blocked[segment]) {
				return fmt.Errorf("group segment %q conflicts with a reserved or root command", segment)
			}
			groups[path] = raw
		}
	}
	for i, spec := range specs {
		group := strings.Join(spec.GroupSegments(), " ")
		for _, raw := range append([]string{spec.Use}, spec.Aliases...) {
			names := strings.Fields(raw)
			if len(names) == 0 {
				return fmt.Errorf("command %q has empty name or alias", spec.Use)
			}
			path := group + " " + names[0]
			if _, ok := groups[path]; ok {
				return fmt.Errorf("command name or alias %q conflicts with a group", path)
			}
			if previous, ok := leaves[path]; ok && previous != i {
				return fmt.Errorf("command path or alias %q conflicts between %q and %q", path, specs[previous].Use, spec.Use)
			}
			leaves[path] = i
		}
	}
	for i, spec := range specs {
		for _, sc := range spec.Shortcuts {
			if sc.Scope != "group" {
				continue
			}
			path := strings.Join(spec.GroupSegments(), " ") + " " + sc.Use
			_, leaf := leaves[path]
			if leaf || groups[path] != "" {
				return fmt.Errorf("shortcut %q conflicts with another command", path)
			}
			leaves[path] = i
		}
	}
	_, err := groupDescriptions(specs)
	return err
}

func reservedGroupCommand(name string) bool {
	switch name {
	case "auth", "login", "commands", "search", "snip", "update", "skill", "__lathe", "help", "completion":
		return true
	}
	return false
}

func rootControlNames(root *cobra.Command) []string {
	var names []string
	for _, child := range root.Commands() {
		if child.Annotations[resourceNamespaceAnnotation] != "" {
			continue
		}
		names = append(names, child.Name())
		names = append(names, child.Aliases...)
	}
	return names
}

func groupCollisionNames(root *cobra.Command) []string {
	var names []string
	var walk func(*cobra.Command)
	walk = func(parent *cobra.Command) {
		for _, child := range parent.Commands() {
			if parent == root || child.Annotations[commandGroupAnnotation] != "" {
				names = append(names, child.Name())
				names = append(names, child.Aliases...)
			}
			walk(child)
		}
	}
	walk(root)
	return names
}

func groupDescriptions(specs []CommandSpec) (map[string]string, error) {
	descriptions := map[string]string{}
	set := func(path, short string) error {
		if short == "" {
			return nil
		}
		if previous := descriptions[path]; previous != "" && previous != short {
			return fmt.Errorf("group %q has conflicting descriptions", path)
		}
		descriptions[path] = short
		return nil
	}
	for _, spec := range specs {
		segments := spec.GroupSegments()
		for prefix, short := range spec.GroupDescriptions {
			if err := ValidateGroupPath(prefix); err != nil {
				return nil, err
			}
			path := strings.Join(strings.Split(strings.ToLower(prefix), "/"), " ")
			group := strings.Join(segments, " ")
			if !strings.HasPrefix(group, path+" ") {
				return nil, fmt.Errorf("group description %q is not an ancestor of %q", prefix, spec.Group)
			}
			if err := set(path, short); err != nil {
				return nil, err
			}
		}
		if err := set(strings.Join(segments, " "), spec.GroupShort); err != nil {
			return nil, err
		}
	}
	for _, spec := range specs {
		segments := spec.GroupSegments()
		if len(segments) == 1 && descriptions[segments[0]] == "" {
			descriptions[segments[0]] = spec.Group + " operations"
		}
	}
	return descriptions, nil
}
