package runtime

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/lathe-cli/lathe/internal/commandname"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

type OperationRef struct {
	Service       string
	OperationID   string
	DropShortcuts bool
}

type CustomCommand struct {
	Command      *cobra.Command
	Parent       []string
	Override     *OperationRef
	Mutation     string
	AuthRequired bool
	Arguments    []string
	Formats      []string
	SearchTerms  []string
}

func RegisterCustom(root *cobra.Command, spec CustomCommand) error {
	c := spec.Command
	if root == nil || root.Parent() != nil || c == nil || c == root || c.Parent() != nil || !c.Runnable() || c.HasSubCommands() || c.GroupID != "" || strings.TrimSpace(c.Short) == "" {
		return fmt.Errorf("provide a root and an unattached runnable leaf with a summary")
	}
	hasHooks := c.PreRun != nil || c.PreRunE != nil || c.PostRun != nil || c.PostRunE != nil
	hasPersistentHooks := c.PersistentPreRun != nil || c.PersistentPreRunE != nil || c.PersistentPostRun != nil || c.PersistentPostRunE != nil
	if c.Args != nil || c.DisableFlagParsing || c.PersistentFlags().HasFlags() || hasHooks || hasPersistentHooks {
		return fmt.Errorf("%q must use CustomCommand.Arguments, local flags and a Run or RunE handler without hooks", c.Name())
	}
	switch spec.Mutation {
	case MutationRead, MutationWrite, MutationUnknown:
	default:
		return fmt.Errorf("%q requires mutation read, write or unknown", c.Name())
	}
	formats := slices.Clone(spec.Formats)
	if len(formats) == 0 {
		formats = FormatterNames()
	}
	if !slices.Contains(formats, "json") {
		return fmt.Errorf("%q must support JSON output", c.Name())
	}
	for i, format := range formats {
		if format == "" {
			return fmt.Errorf("output format cannot be empty")
		}
		format = NormalizeOutputFormat(format)
		if slices.Contains(formats[:i], format) {
			return fmt.Errorf("duplicate output format %q", format)
		}
		formats[i] = format
		if _, ok := lookupFormatter(format); !ok {
			return fmt.Errorf("unknown output format %q", format)
		}
	}
	for _, arg := range spec.Arguments {
		if !customToken(arg) {
			return fmt.Errorf("invalid argument name %q", arg)
		}
	}
	if err := validateCustomFlags(root, c); err != nil {
		return err
	}

	entry := CatalogCommand{
		Kind: "custom", Mutation: spec.Mutation, Auth: CatalogAuth{Required: spec.AuthRequired},
		DryRun: &CatalogDryRun{Mode: DryRunUnsupported}, Arguments: spec.Arguments,
		Output: CatalogOutput{Formats: formats}, SearchTerms: spec.SearchTerms,
	}
	parent := root
	var replaced *cobra.Command
	var shortcuts []*cobra.Command
	aliases := slices.Clone(c.Aliases)
	var branch *cobra.Command
	var attach *cobra.Command
	if ref := spec.Override; ref != nil {
		if len(spec.Parent) != 0 || strings.TrimSpace(ref.OperationID) == "" {
			return fmt.Errorf("an override requires an operation ID and no parent path")
		}
		target, err := overrideTarget(root, *ref)
		if err != nil {
			return err
		}
		for _, name := range target.Path[:len(target.Path)-1] {
			parent = findChildCommand(parent, name)
		}
		replaced = findChildCommand(parent, target.Path[len(target.Path)-1])
		if replaced == nil || replaced.Annotations[operationAnnotation] != "true" {
			return fmt.Errorf("operation %q is not a generated leaf", ref.OperationID)
		}
		if replaced.Name() != c.Use {
			return fmt.Errorf("override %q must use command name %q", ref.OperationID, replaced.Name())
		}
		if len(target.Shortcuts) > 0 && !ref.DropShortcuts {
			return fmt.Errorf("operation %q has shortcuts, set DropShortcuts to remove them", ref.OperationID)
		}
		for _, shortcut := range target.Shortcuts {
			owner := root
			if shortcut.Scope == "group" {
				owner = parent
			}
			child := findChildCommand(owner, shortcut.Use)
			if child == nil || child.Name() != shortcut.Use || child.Annotations[shortcutAnnotation] != "true" {
				return fmt.Errorf("missing generated shortcut %q", shortcut.Use)
			}
			shortcuts = append(shortcuts, child)
		}
		for _, alias := range replaced.Aliases {
			if !slices.Contains(aliases, alias) {
				aliases = append(aliases, alias)
			}
		}
		entry.OperationID, entry.Service, entry.Group = target.OperationID, target.Service, target.Group
	} else {
		group := spec.Parent
		for i, name := range spec.Parent {
			if !customToken(name) || i == 0 && commandname.Reserved(name) {
				return fmt.Errorf("invalid custom parent %q", name)
			}
			child := findChildCommand(parent, name)
			if child == nil {
				child = helpCommand(name, name+" operations")
				child.Annotations = map[string]string{resourceNamespaceAnnotation: "true", commandGroupAnnotation: strings.Join(spec.Parent[:i+1], " ")}
				if branch == nil {
					branch, attach = child, parent
				} else {
					parent.AddCommand(child)
				}
			} else if child.Name() != name || child.Annotations[resourceNamespaceAnnotation] == "" {
				return fmt.Errorf("%q conflicts with an existing command or alias", name)
			} else if i == 0 && child.Annotations[moduleAnnotation] != "" {
				entry.Service = name
				group = group[1:]
			}
			parent = child
		}
		entry.Group = strings.Join(group, "/")
	}
	names := append([]string{c.Use}, aliases...)
	for i, name := range names {
		if !customToken(name) || parent == root && commandname.Reserved(name) || slices.Contains(names[:i], name) {
			return fmt.Errorf("invalid or reserved command name %q", name)
		}
		if existing := findChildCommand(parent, name); existing != nil && existing != replaced {
			return fmt.Errorf("command name %q conflicts with an existing command or alias", name)
		}
	}
	c.Aliases = aliases
	c.Args = UsageArgs(cobra.ExactArgs(len(spec.Arguments)))
	for _, arg := range spec.Arguments {
		c.Use += " <" + arg + ">"
	}
	wireCustom(c, formats, &entry)
	if branch != nil {
		attach.AddCommand(branch)
	}
	if replaced != nil {
		parent.RemoveCommand(replaced)
		for _, shortcut := range shortcuts {
			shortcut.Parent().RemoveCommand(shortcut)
		}
	}
	parent.AddCommand(c)
	if root.Annotations == nil {
		root.Annotations = map[string]string{}
	}
	path := strings.TrimPrefix(c.CommandPath(), root.CommandPath()+" ")
	root.Annotations[customPrefix+path] = c.Annotations[catalogCommandAnnotation]
	for p := parent; p != root; p = p.Parent() {
		p.Hidden = true
		for _, child := range p.Commands() {
			if !child.Hidden {
				p.Hidden = false
				break
			}
		}
	}
	return nil
}

func customToken(name string) bool {
	return !strings.Contains(name, "/") && ValidateGroupPath(name) == nil
}

func validateCustomFlags(root, c *cobra.Command) error {
	var err error
	globals := root.PersistentFlags()
	c.Flags().VisitAll(func(f *pflag.Flag) {
		reserved := f.Name == "json" || f.Name == "help" || f.Name == "version" || globals.Lookup(f.Name) != nil
		short := f.Shorthand
		conflict := short != "" && (len(short) != 1 || short == "h" || short == "v" || globals.ShorthandLookup(short) != nil)
		invalidDryRun := f.Name == "dry-run" && (f.Value.Type() != "bool" || f.DefValue != "false" || f.NoOptDefVal != "true")
		if !customToken(f.Name) || reserved || conflict || invalidDryRun {
			err = fmt.Errorf("invalid or reserved flag --%s on %q", f.Name, c.Name())
		}
	})
	return err
}

func wireCustom(c *cobra.Command, formats []string, entry *CatalogCommand) {
	c.PreRunE = func(cmd *cobra.Command, _ []string) error {
		if err := cmd.ValidateRequiredFlags(); err != nil {
			return UsageError(cmd, WithUsageDetail(err, requiredFlagsDetail(cmd)))
		}
		format, err := OutputMode(cmd, true)
		if err != nil {
			return err
		}
		if !slices.Contains(formats, format) {
			return InvalidOutputFormat(cmd, formats...)
		}
		return nil
	}
	projectCustom(c, entry)
	raw, _ := json.Marshal(entry)
	if c.Annotations == nil {
		c.Annotations = map[string]string{}
	}
	c.Annotations[catalogCommandAnnotation] = string(raw)
}

func projectCustom(c *cobra.Command, entry *CatalogCommand) {
	entry.Use, entry.Summary, entry.Description, entry.Example = c.Use, c.Short, c.Long, c.Example
	entry.Hidden, entry.Deprecated, entry.Aliases = c.Hidden, c.Deprecated != "", c.Aliases
	entry.Flags = []CatalogFlag{}
	c.Flags().VisitAll(func(f *pflag.Flag) {
		if f.Name == "help" || c.Root().PersistentFlags().Lookup(f.Name) == f {
			return
		}
		flag := CatalogFlag{
			Key: f.Name, Name: f.Name, Flag: f.Name, Location: "local", Type: f.Value.Type(),
			Required: slices.Contains(f.Annotations[cobra.BashCompOneRequiredFlag], "true"),
			Default:  f.DefValue, Help: f.Usage, Hidden: f.Hidden, Deprecated: f.Deprecated != "",
		}
		if f.Shorthand != "" {
			flag.Aliases = []string{f.Shorthand}
		}
		entry.Flags = append(entry.Flags, flag)
	})
}

const (
	operationAnnotation = "lathe.generated.operation"
	moduleAnnotation    = "lathe.module"
	shortcutAnnotation  = "lathe.shortcut"
	customPrefix        = "lathe.custom."
)

func ValidateCustomCommands(root *cobra.Command) error {
	for key, expected := range root.Annotations {
		if !strings.HasPrefix(key, customPrefix) {
			continue
		}
		path := strings.TrimPrefix(key, customPrefix)
		c := root
		for _, name := range strings.Fields(path) {
			var next *cobra.Command
			for _, child := range c.Commands() {
				if child.Name() == name || child.HasAlias(name) {
					if next != nil || child.Name() != name {
						return fmt.Errorf("ambiguous custom command %q", path)
					}
					next = child
				}
			}
			if next == nil {
				return fmt.Errorf("missing custom command %q", path)
			}
			c = next
		}
		entry, ok := catalogCommandFromAnnotation(c, nil)
		if !ok || entry.Kind != "custom" || !c.Runnable() || c.DisableFlagParsing || c.HasSubCommands() || c.PersistentFlags().HasFlags() || c.Annotations[catalogCommandAnnotation] != expected {
			return fmt.Errorf("custom command %q differs from its registration", path)
		}
		projectCustom(c, &entry)
		raw, _ := json.Marshal(entry)
		if string(raw) != expected || entry.DryRun.Flag != WiredDryRunFlag(c) {
			return fmt.Errorf("flags or metadata changed for custom command %q", path)
		}
	}
	return nil
}

func overrideTarget(root *cobra.Command, ref OperationRef) (CatalogCommand, error) {
	var target CatalogCommand
	for _, item := range BuildCatalog(root, CatalogOptions{IncludeHidden: true}).Commands {
		if item.Shortcut || len(item.Path) < 2 || item.OperationID != ref.OperationID || ref.Service != "" && item.Service != ref.Service {
			continue
		}
		if item.Kind != "operation" && item.Kind != "custom" {
			continue
		}
		if target.Kind != "" {
			return target, fmt.Errorf("ambiguous operation %q, specify a unique service and operation ID", ref.OperationID)
		}
		target = item
	}
	if target.Kind != "operation" {
		return target, fmt.Errorf("no generated operation matches %q", ref.OperationID)
	}
	return target, nil
}
