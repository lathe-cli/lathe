package runtime

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/lathe-cli/lathe/internal/commandname"

	"github.com/spf13/cobra"
)

const ModuleGroupID = "modules"

func AssertSchema(generated int) error {
	if generated != SchemaVersion {
		return fmt.Errorf(
			"lathe schema mismatch: generated code uses schema %d but runtime expects %d — re-run codegen",
			generated, SchemaVersion,
		)
	}
	return nil
}

const completionRootName = "completion"

func Build(root *cobra.Command, service string, specs []CommandSpec) error {
	svc := helpCommand(service, service+" API")
	if findChildCommand(root, svc.Name()) != nil || svc.Name() == completionRootName {
		return fmt.Errorf("module command %q conflicts with an existing root command", service)
	}
	groups, err := buildGroups(root, service, specs)
	if err != nil {
		return err
	}
	svc.GroupID = ModuleGroupID
	svc.Annotations = map[string]string{resourceNamespaceAnnotation: "true", moduleAnnotation: service}
	svc.Hidden = len(groups) > 0
	for _, group := range groups {
		svc.Hidden = svc.Hidden && group.Hidden
		svc.AddCommand(group)
	}
	if err := ValidateShortcuts(specs, rootCommandNames(root, svc)); err != nil {
		return err
	}
	root.AddCommand(svc)
	return mountShortcuts(root, service, specs)
}

func BuildFlat(root *cobra.Command, service string, specs []CommandSpec) error {
	groups, err := buildGroups(root, service, specs)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, group := range groups {
		group.GroupID = ModuleGroupID
		name := group.Name()
		if seen[name] {
			return fmt.Errorf("flat mount command %q conflicts with another generated command", name)
		}
		seen[name] = true
		if findChildCommand(root, name) != nil || name == completionRootName {
			return fmt.Errorf("flat mount command %q conflicts with existing root command", name)
		}
	}
	if err := ValidateShortcuts(specs, rootCommandNames(root, groups...)); err != nil {
		return err
	}
	root.AddCommand(groups...)
	return mountShortcuts(root, service, specs)
}

func buildGroups(root *cobra.Command, service string, specs []CommandSpec) ([]*cobra.Command, error) {
	if err := ValidateCommandGroups(specs, rootControlNames(root)); err != nil {
		return nil, err
	}
	groups := map[string]*cobra.Command{}
	ordered := make([]*cobra.Command, 0)
	descriptions, err := groupDescriptions(specs)
	if err != nil {
		return nil, err
	}
	for _, s := range specs {
		if err := validateParamFlagsForCommand(root, s.Params); err != nil {
			return nil, fmt.Errorf("command %q: %w", s.Use, err)
		}
		segments := s.GroupSegments()
		var parent *cobra.Command
		ancestors := make([]*cobra.Command, 0, len(segments))
		for i, segment := range segments {
			path := strings.Join(segments[:i+1], " ")
			g := groups[path]
			if g == nil {
				short := descriptions[path]
				if short == "" {
					short = segment + " operations"
				}
				g = helpCommand(segment, short)
				g.Hidden = true
				g.Annotations = map[string]string{resourceNamespaceAnnotation: "true"}
				groups[path] = g
				if parent == nil {
					ordered = append(ordered, g)
				} else {
					parent.AddCommand(g)
				}
			}
			if len(segments) > 1 {
				g.Annotations[commandGroupAnnotation] = path
			}
			parent = g
			ancestors = append(ancestors, g)
		}
		c := buildCmd(s, root)
		if err := attachCatalogCommand(c, service, s); err != nil {
			return nil, err
		}
		c.Annotations[operationAnnotation] = "true"
		for _, g := range ancestors {
			g.Hidden = g.Hidden && c.Hidden
		}
		parent.AddCommand(c)
		for _, shortcut := range s.Shortcuts {
			if shortcut.Scope != "group" {
				continue
			}
			cmd, err := buildShortcut(root, service, s, shortcut)
			if err != nil {
				return nil, err
			}
			parent.AddCommand(cmd)
			for _, g := range ancestors {
				g.Hidden = false
			}
		}
	}
	return ordered, nil
}

func helpCommand(use, short string) *cobra.Command {
	summary, _, _ := strings.Cut(strings.TrimSpace(short), "\n")
	return &cobra.Command{
		Use:   use,
		Short: strings.TrimSpace(summary),
		Long:  short,
		Args:  UsageSubcommands,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}
}

func buildShortcut(root *cobra.Command, service string, spec CommandSpec, shortcut CommandShortcut) (*cobra.Command, error) {
	target, err := shortcutSpec(spec, shortcut)
	if err != nil {
		return nil, err
	}
	cmd := buildCmd(target, root)
	cmd.Annotations[shortcutAnnotation] = "true"
	if spec.Hidden || shortcut.Scope == "group" || len(shortcut.Body) > 0 {
		if err := attachCatalogCommand(cmd, service, target); err != nil {
			return nil, err
		}
	}
	return cmd, nil
}

func mountShortcuts(root *cobra.Command, service string, specs []CommandSpec) error {
	for _, spec := range specs {
		for _, shortcut := range spec.Shortcuts {
			if shortcut.Scope == "group" {
				continue
			}
			cmd, err := buildShortcut(root, service, spec, shortcut)
			if err != nil {
				return err
			}
			cmd.GroupID = ModuleGroupID
			root.AddCommand(cmd)
		}
	}
	return nil
}

func ValidateShortcuts(specs []CommandSpec, rootNames []string) error {
	roots := map[string]bool{}
	for _, name := range rootNames {
		if name != "" {
			roots[name] = true
		}
	}
	seen := map[string]bool{}
	for _, spec := range specs {
		for _, shortcut := range spec.Shortcuts {
			name, err := shortcutName(shortcut.Use, spec.Use)
			if err != nil {
				return err
			}
			if shortcut.Scope == "group" {
				if _, err := shortcutSpec(spec, shortcut); err != nil {
					return err
				}
				continue
			}
			if roots[name] {
				return fmt.Errorf("shortcut %q conflicts with root command", name)
			}
			if seen[name] {
				return fmt.Errorf("shortcut %q conflicts with another shortcut", name)
			}
			seen[name] = true
			if _, err := shortcutSpec(spec, shortcut); err != nil {
				return err
			}
		}
	}
	return nil
}

func rootCommandNames(root *cobra.Command, planned ...*cobra.Command) []string {
	names := []string{completionRootName}
	names = append(names, groupCollisionNames(root)...)
	for _, cmd := range planned {
		names = append(names, cmd.Name())
		names = append(names, cmd.Aliases...)
	}
	return names
}

func shortcutSpec(spec CommandSpec, shortcut CommandShortcut) (CommandSpec, error) {
	name, err := shortcutName(shortcut.Use, spec.Use)
	if err != nil {
		return CommandSpec{}, err
	}
	if shortcut.Scope != "" && shortcut.Scope != "group" {
		return CommandSpec{}, fmt.Errorf("shortcut %q scope must be group or omitted", name)
	}
	if (shortcut.Scope != "" || len(shortcut.Body) > 0) && (!customToken(name) || commandname.Reserved(name)) {
		return CommandSpec{}, fmt.Errorf("invalid shortcut name %q", name)
	}
	target := spec
	target.Hidden = false
	target.Use = name
	target.Aliases = nil
	target.Shortcuts = nil
	target.Params = append([]ParamSpec(nil), spec.Params...)
	set := map[int]string{}
	for key, value := range shortcut.Params {
		i := shortcutParamIndex(spec, key)
		if i < 0 {
			return CommandSpec{}, fmt.Errorf("shortcut %q param %q does not match command %q", name, key, spec.Use)
		}
		if prior, ok := set[i]; ok && prior != key {
			return CommandSpec{}, fmt.Errorf("shortcut %q sets param %q more than once", name, spec.Params[i].Name)
		}
		if err := validateShortcutParamValue(spec.Params[i], value); err != nil {
			return CommandSpec{}, fmt.Errorf("shortcut %q param %q: %w", name, key, err)
		}
		set[i] = key
		if start := strings.LastIndex(target.Params[i].Help, " ("); start >= 0 && strings.HasSuffix(target.Params[i].Help, ")") {
			parts := strings.Split(target.Params[i].Help[start+2:len(target.Params[i].Help)-1], ", ")
			if len(parts) >= 2 && parts[0] == target.Params[i].In && parts[1] == "required" {
				target.Params[i].Help = target.Params[i].Help[:start] + " (" + strings.Join(append(parts[:1], parts[2:]...), ", ") + ")"
			}
		}
		target.Params[i].Default = value
		target.Params[i].Required = false
		target.Params[i].Context = ""
	}
	if len(shortcut.Body) > 0 {
		for index := range set {
			if spec.Params[index].In == InBody {
				return CommandSpec{}, fmt.Errorf("use body for shortcut body fields")
			}
		}
		if err := applyPreset(&target, shortcut.Body); err != nil {
			return CommandSpec{}, fmt.Errorf("shortcut %q: %w", name, err)
		}
	}
	return target, nil
}

func shortcutName(use string, target string) (string, error) {
	name := strings.TrimSpace(use)
	if name == "" || name != use || len(strings.Fields(name)) != 1 {
		return "", fmt.Errorf("shortcut for command %q must be a single command name", target)
	}
	return name, nil
}

func shortcutParamIndex(spec CommandSpec, key string) int {
	index, _ := runtimeParamIndex(spec.Params, key)
	return index
}

func validateShortcutParamValue(p ParamSpec, value string) error {
	if strings.HasPrefix(p.GoType, "[]") {
		return fmt.Errorf("repeated params are not supported")
	}
	switch {
	case (p.In == InPath || p.In == InHeader) && p.GoType != "" && p.GoType != "string":
		return fmt.Errorf("type %s is not supported for %s params", p.GoType, p.In)
	case p.In == InFormData && p.GoType == "float64":
		return fmt.Errorf("type %s is not supported for %s params", p.GoType, p.In)
	case p.In != InVariable && p.In != InBody && p.GoType == "float64":
		return fmt.Errorf("type %s is not supported for %s params", p.GoType, p.In)
	}
	switch p.GoType {
	case "int64":
		_, err := strconv.ParseInt(value, 10, 64)
		return err
	case "float64":
		_, err := strconv.ParseFloat(value, 64)
		return err
	case "bool":
		if value != "true" && value != "false" {
			return fmt.Errorf("must be true or false")
		}
	}
	return nil
}
