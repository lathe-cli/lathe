package render

import (
	"fmt"
	"strings"

	"github.com/lathe-cli/lathe/internal/commandname"
	"github.com/lathe-cli/lathe/pkg/config"
	"github.com/lathe-cli/lathe/pkg/runtime"
)

func ResolveFlatCommandPath(policy string, moduleCount int, specs []runtime.CommandSpec) (bool, error) {
	if err := validateCommandPaths(specs); err != nil {
		return false, err
	}
	if policy == "" {
		policy = config.CommandPathAuto
	}
	if moduleCount != 1 {
		if policy == config.CommandPathFlat {
			return false, fmt.Errorf("cli.command_path=flat requires exactly one source module")
		}
		return false, nil
	}
	switch policy {
	case config.CommandPathNamespaced:
		return false, nil
	case config.CommandPathFlat:
		if conflict, ok := flatPathConflict(specs); ok {
			return false, fmt.Errorf("cli.command_path=flat conflicts with command %q", conflict)
		}
		return true, nil
	case config.CommandPathAuto:
		_, conflict := flatPathConflict(specs)
		return !conflict, nil
	default:
		return false, fmt.Errorf("unknown cli.command_path %q", policy)
	}
}

func RewriteCommandExamples(cli, module string, specs []runtime.CommandSpec, flat bool) []runtime.CommandSpec {
	if cli == "" {
		return specs
	}
	paths := map[string]string{}
	for _, spec := range specs {
		for _, name := range append([]string{spec.Use}, spec.Aliases...) {
			spec.Use = commandUseName(name)
			target := strings.Join(commandPath(cli, module, spec, flat), " ")
			for _, mode := range []bool{false, true} {
				for _, path := range [][]string{commandPath(cli, module, spec, mode), legacyCommandPath(cli, module, spec, mode)} {
					key := strings.Join(path, " ")
					if previous, ok := paths[key]; ok && previous != target {
						paths[key] = key
					} else {
						paths[key] = target
					}
				}
			}
		}
	}
	rewritten := make([]runtime.CommandSpec, 0, len(specs))
	for _, spec := range specs {
		next := cloneCommandSpec(spec)
		next.Example = rewriteExample(next.Example, cli, paths)
		for i := range next.Examples {
			example := &next.Examples[i]
			example.Command = rewriteExample(example.Command, cli, paths)
			for j, followUp := range example.FollowUpCommands {
				example.FollowUpCommands[j] = rewriteExample(followUp, cli, paths)
			}
		}
		rewritten = append(rewritten, next)
	}
	return rewritten
}

func rewriteExample(example, cli string, paths map[string]string) string {
	if example == "" {
		return ""
	}
	lines := strings.Split(example, "\n")
	var quote byte
	continued := false
	for i, line := range lines {
		command := strings.TrimLeft(line, " \t")
		if quote == 0 && !continued && strings.HasPrefix(command, cli+" ") {
			end := len(strings.TrimSuffix(command, "\r"))
			if flags := strings.Index(command, " -"); flags >= 0 {
				end = flags
			}
			for end > len(cli) {
				if target, ok := paths[command[:end]]; ok {
					lines[i] = line[:len(line)-len(command)] + target + command[end:]
					break
				}
				end = strings.LastIndexAny(command[:end], " \t")
			}
		}
		continued = false
		for j := 0; j < len(line); j++ {
			ch := line[j]
			switch {
			case ch == '\\' && quote != '\'':
				j++
				continued = j == len(line)
			case quote != 0:
				if ch == quote {
					quote = 0
				}
			case ch == '\'' || ch == '"' || ch == '`':
				quote = ch
			case ch == '#' && (j == 0 || line[j-1] == ' ' || line[j-1] == '\t'):
				j = len(line)
			case strings.HasPrefix(line[j:], "<<"):
				return strings.Join(lines, "\n")
			}
		}
	}
	return strings.Join(lines, "\n")
}

func flatPathConflict(specs []runtime.CommandSpec) (string, bool) {
	for _, spec := range specs {
		name := spec.GroupSegments()[0]
		if name == "" {
			continue
		}
		if commandname.Reserved(name) {
			return name, true
		}
	}
	return "", false
}

func validateCommandPaths(specs []runtime.CommandSpec) error {
	type commandName struct {
		spec  runtime.CommandSpec
		alias bool
		index int
	}
	seen := map[string]commandName{}
	groups := map[string]string{}
	for specIndex, spec := range specs {
		group := strings.Join(spec.GroupSegments(), " ")
		if previous, ok := groups[group]; ok && previous != spec.Group {
			return fmt.Errorf("group %q conflicts with group %q at generated path %q", spec.Group, previous, group)
		}
		groups[group] = spec.Group
		use := commandUseName(spec.Use)
		if group == "" || use == "" {
			return fmt.Errorf("command %q has empty generated path", commandIdentity(spec))
		}
		names := append([]string{use}, spec.Aliases...)
		for i, raw := range names {
			name := commandUseName(raw)
			if name == "" {
				return fmt.Errorf("command %q has empty alias", commandIdentity(spec))
			}
			cmdPath := group + " " + name
			if prev, ok := seen[cmdPath]; ok {
				if prev.index == specIndex {
					continue
				}
				kind := "command path"
				if i > 0 || prev.alias {
					kind = "command alias path"
				}
				return fmt.Errorf("%s %q conflicts between %s and %s", kind, cmdPath, commandDebugIdentity(prev.spec), commandDebugIdentity(spec))
			}
			seen[cmdPath] = commandName{spec: spec, alias: i > 0, index: specIndex}
		}
	}
	return runtime.ValidateCommandGroups(specs, nil)
}

func commandUseName(use string) string {
	fields := strings.Fields(use)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

func commandIdentity(spec runtime.CommandSpec) string {
	if spec.OperationID != "" {
		return spec.OperationID
	}
	if spec.Group != "" || spec.Use != "" {
		return strings.TrimSpace(spec.Group + " " + spec.Use)
	}
	return spec.PathTpl
}

func commandDebugIdentity(spec runtime.CommandSpec) string {
	var parts []string
	if spec.OperationID != "" {
		parts = append(parts, fmt.Sprintf("operationId=%q", spec.OperationID))
	}
	if spec.Method != "" || spec.PathTpl != "" {
		parts = append(parts, fmt.Sprintf("http=%q", strings.TrimSpace(spec.Method+" "+spec.PathTpl)))
	}
	if spec.Group != "" || spec.Use != "" {
		parts = append(parts, fmt.Sprintf("command=%q", strings.TrimSpace(spec.Group+" "+spec.Use)))
	}
	if len(parts) == 0 {
		return fmt.Sprintf("%q", commandIdentity(spec))
	}
	return strings.Join(parts, ", ")
}

func rootCommandName(use string) string {
	fields := strings.Fields(strings.ToLower(use))
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

func ValidateModuleNames(names []string) error {
	seen := map[string]bool{}
	for _, raw := range names {
		name := rootCommandName(raw)
		if name == "" {
			return fmt.Errorf("module name %q has empty generated root command", raw)
		}
		if commandname.Reserved(name) {
			return fmt.Errorf("module name %q conflicts with a reserved root command", raw)
		}
		if seen[name] {
			return fmt.Errorf("module name %q is mounted more than once", raw)
		}
		seen[name] = true
	}
	return nil
}

func ValidateShortcuts(moduleNames []string, specs []runtime.CommandSpec, flat bool) error {
	rootNames := commandname.ReservedRoots()
	if flat {
		seen := map[string]bool{}
		for _, spec := range specs {
			name := spec.GroupSegments()[0]
			if !seen[name] {
				rootNames = append(rootNames, name)
				seen[name] = true
			}
		}
		return runtime.ValidateShortcuts(specs, rootNames)
	}
	rootNames = append(rootNames, moduleNames...)
	return runtime.ValidateShortcuts(specs, rootNames)
}
