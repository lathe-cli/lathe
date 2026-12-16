package runtime

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/spf13/cobra"
)

var catalogSchemaDefs sync.Map

const catalogCommandAnnotation = "lathe.catalog.command"

const catalogCapabilitiesAnnotation = "lathe.catalog.capabilities"

func AttachCatalogCommand(cmd *cobra.Command, service string, spec CommandSpec) {
	entry := catalogCommand(service, spec, nil)
	entry.Shortcut = cmd.Annotations[shortcutAnnotation] == "true"
	if flag := WiredDryRunFlag(cmd); flag != "" {
		entry.DryRun = &CatalogDryRun{Mode: DryRunHTTPPreview, Flag: flag}
	}
	controls := CommandControls(cmd)
	if entry.Body != nil {
		entry.Body.Flags = controls.Body
	}
	if entry.Output.Pagination != nil {
		entry.Output.Pagination.AllFlag = controls.All
		entry.Output.Pagination.MaxPagesFlag = controls.MaxPages
	}
	if entry.Output.Streaming != nil {
		entry.Output.Streaming.Flag = controls.Stream
	}
	entry.Output.WaitFlag = controls.Wait
	if flag := controls.OutputFile; flag != "" {
		entry.Output.Binary = &CatalogBinaryOutput{Flag: flag}
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		panic(err)
	}
	if cmd.Annotations == nil {
		cmd.Annotations = map[string]string{}
	}
	cmd.Annotations[catalogCommandAnnotation] = string(raw)
	if spec.RequestBody != nil && len(spec.RequestBody.Defs) > 0 {
		catalogSchemaDefs.Store(cmd, spec.RequestBody.Defs)
	}
}

func WiredDryRunFlag(cmd *cobra.Command) string {
	if cmd == nil || cmd.Annotations == nil {
		return ""
	}
	return CommandControls(cmd).DryRun
}

func attachCatalogWorkflowCommand(cmd *cobra.Command, spec WorkflowSpec) {
	entry := catalogWorkflowCommand(spec, nil)
	raw, err := json.Marshal(entry)
	if err != nil {
		panic(err)
	}
	if cmd.Annotations == nil {
		cmd.Annotations = map[string]string{}
	}
	cmd.Annotations[catalogCommandAnnotation] = string(raw)
}

func AttachCapability(root *cobra.Command, capability string) {
	if root == nil || capability == "" {
		return
	}
	values := append(capabilitiesFromAnnotation(root), capability)
	values = normalizeCapabilities(values)
	if root.Annotations == nil {
		root.Annotations = map[string]string{}
	}
	root.Annotations[catalogCapabilitiesAnnotation] = strings.Join(values, ",")
}

func HasCapability(root *cobra.Command, capability string) bool {
	for _, value := range Capabilities(root) {
		if value == capability {
			return true
		}
	}
	return false
}

func Capabilities(root *cobra.Command) []string {
	return normalizeCapabilities(capabilitiesFromAnnotation(root))
}

func BuildCatalog(root *cobra.Command, opts CatalogOptions) Catalog {
	if opts.CLIName == "" {
		opts.CLIName = root.Use
	}
	capabilities := normalizeCapabilities(append(append([]string(nil), opts.Capabilities...), Capabilities(root)...))
	commands := make([]CatalogCommand, 0)
	var cmdDefs []map[string]*SchemaSpec
	walkCatalogWithDefs(root, nil, opts, &commands, &cmdDefs)
	order := make([]int, len(commands))
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(i, j int) bool {
		return slices.Compare(commands[order[i]].Path, commands[order[j]].Path) < 0
	})
	sortedCommands := make([]CatalogCommand, len(commands))
	sortedDefs := make([]map[string]*SchemaSpec, len(commands))
	for i, idx := range order {
		sortedCommands[i] = commands[idx]
		sortedDefs[i] = cmdDefs[idx]
	}
	mergedDefs := mergeCatalogDefs(sortedCommands, sortedDefs)
	return Catalog{
		CatalogSchemaVersion: CatalogSchemaVersion,
		CLI:                  CatalogCLI{Name: opts.CLIName, Version: opts.CLIVersion, Capabilities: capabilities},
		Output:               CatalogOutputFormats{DefaultFormat: defaultCommandOutput(root), Formats: FormatterNames()},
		Defs:                 mergedDefs,
		Commands:             sortedCommands,
	}
}

func mergeCatalogDefs(commands []CatalogCommand, perCommand []map[string]*SchemaSpec) map[string]*SchemaSpec {
	out := map[string]*SchemaSpec{}
	merger := newSchemaDefMerger(out)
	for i := range commands {
		body := commands[i].Body
		if body == nil || body.Schema == nil {
			continue
		}
		prefix := commands[i].Service
		if prefix == "" {
			prefix = "cmd"
		}
		body.Schema = merger.merge(body.Schema, perCommand[i], func(name string, attempt int) string {
			if attempt == 1 {
				return prefix + "." + name
			}
			return fmt.Sprintf("%s.%s.%d", prefix, name, attempt)
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func capabilitiesFromAnnotation(root *cobra.Command) []string {
	if root == nil || root.Annotations == nil {
		return nil
	}
	raw := root.Annotations[catalogCapabilitiesAnnotation]
	if raw == "" {
		return nil
	}
	return strings.Split(raw, ",")
}

func normalizeCapabilities(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

func FindCatalogCommand(root *cobra.Command, path []string, opts CatalogOptions) (CatalogCommand, bool) {
	cmd, entry, ok := findCatalogNode(root, path, opts)
	if !ok {
		return CatalogCommand{}, false
	}
	if entry.Body != nil && entry.Body.Schema != nil {
		if defs := commandSchemaDefs(cmd); len(defs) > 0 {
			entry.Body.Schema = attachReachableDefs(entry.Body.Schema, defs)
		}
	}
	return entry, true
}

func FindCatalogBodyPath(root *cobra.Command, cmdPath []string, bodyPath string, opts CatalogOptions) (CatalogBodyPath, bool, error) {
	cmd, entry, ok := findCatalogNode(root, cmdPath, opts)
	if !ok {
		return CatalogBodyPath{}, false, nil
	}
	defs := commandSchemaDefs(cmd)
	if len(defs) == 0 && entry.Body != nil && entry.Body.Schema != nil {
		defs = entry.Body.Schema.Defs
	}
	result, err := InspectCatalogBodyPath(entry, defs, bodyPath)
	return result, true, err
}

func findCatalogNode(root *cobra.Command, path []string, opts CatalogOptions) (*cobra.Command, CatalogCommand, bool) {
	cur := root
	canonical := make([]string, 0, len(path))
	for _, segment := range path {
		child := findChildCommand(cur, segment)
		if child == nil {
			return findCatalogShortcutNode(root, path, opts)
		}
		canonical = append(canonical, child.Name())
		cur = child
	}
	cmd, ok := catalogCommandFromAnnotation(cur, canonical)
	if !ok || (!opts.IncludeHidden && cmd.Hidden) {
		return findCatalogShortcutNode(root, path, opts)
	}
	if !opts.IncludeHidden {
		cmd.Flags = visibleCatalogFlags(cmd.Flags)
	}
	return cur, cmd, true
}

func findCatalogShortcutNode(root *cobra.Command, path []string, opts CatalogOptions) (*cobra.Command, CatalogCommand, bool) {
	if len(path) != 1 {
		return nil, CatalogCommand{}, false
	}
	var foundCmd *cobra.Command
	var foundEntry CatalogCommand
	var walk func(*cobra.Command, []string) bool
	walk = func(node *cobra.Command, curPath []string) bool {
		nextPath := slices.Clone(curPath)
		if node != nil && node.Parent() != nil {
			nextPath = append(nextPath, node.Name())
		}
		if entry, ok := catalogCommandFromAnnotation(node, nextPath); ok {
			if opts.IncludeHidden || !entry.Hidden {
				for _, shortcut := range entry.Shortcuts {
					if shortcut.Scope == "" && shortcut.Use == path[0] {
						if !opts.IncludeHidden {
							entry.Flags = visibleCatalogFlags(entry.Flags)
						}
						foundCmd = node
						foundEntry = entry
						return true
					}
				}
			}
		}
		for _, child := range node.Commands() {
			if walk(child, nextPath) {
				return true
			}
		}
		return false
	}
	if walk(root, nil) {
		return foundCmd, foundEntry, true
	}
	return nil, CatalogCommand{}, false
}

func commandSchemaDefs(cmd *cobra.Command) map[string]*SchemaSpec {
	if cmd == nil {
		return nil
	}
	raw, ok := catalogSchemaDefs.Load(cmd)
	if !ok {
		return nil
	}
	defs, _ := raw.(map[string]*SchemaSpec)
	return defs
}

func walkCatalogWithDefs(cmd *cobra.Command, path []string, opts CatalogOptions, out *[]CatalogCommand, outDefs *[]map[string]*SchemaSpec) {
	path = slices.Clone(path)
	if cmd != nil && cmd.Parent() != nil {
		path = append(path, cmd.Name())
	}
	if cc, ok := catalogCommandFromAnnotation(cmd, path); ok {
		if opts.IncludeHidden || !cc.Hidden {
			if !opts.IncludeHidden {
				cc.Flags = visibleCatalogFlags(cc.Flags)
			}
			*out = append(*out, cc)
			*outDefs = append(*outDefs, commandSchemaDefs(cmd))
		}
	}
	for _, child := range cmd.Commands() {
		walkCatalogWithDefs(child, path, opts, out, outDefs)
	}
}

func catalogObjectSchema(root *SchemaSpec, defs map[string]*SchemaSpec) *SchemaSpec {
	if root == nil || len(root.AllOf) == 0 {
		return root
	}
	out := *root
	out.Properties = map[string]*SchemaSpec{}
	out.PatternProperties = map[string]*SchemaSpec{}
	out.Required = nil
	seen := map[*SchemaSpec]bool{}
	var collect func(*SchemaSpec)
	collect = func(node *SchemaSpec) {
		if node == nil || seen[node] {
			return
		}
		seen[node] = true
		if name := SchemaDefName(node.Ref); name != "" {
			collect(defs[name])
		}
		maps.Copy(out.Properties, node.Properties)
		maps.Copy(out.PatternProperties, node.PatternProperties)
		out.Required = append(out.Required, node.Required...)
		for _, branch := range node.AllOf {
			collect(branch)
		}
	}
	collect(root)
	return &out
}

func InspectCatalogBodyPath(entry CatalogCommand, defs map[string]*SchemaSpec, rawPath string) (CatalogBodyPath, error) {
	if entry.Body == nil || entry.Body.Schema == nil {
		return CatalogBodyPath{}, WithUsageDetail(fmt.Errorf("command has no compiled request body schema"), "command has no compiled request body schema")
	}
	if len(defs) == 0 && len(entry.Body.Schema.Defs) > 0 {
		defs = entry.Body.Schema.Defs
	}
	cleanPath := strings.TrimSpace(rawPath)
	if cleanPath == "." {
		cleanPath = ""
	}
	current := entry.Body.Schema
	currentRef := SchemaDefName(current.Ref)
	currentRequired := entry.Body.Required && !entry.Body.EmptyObject
	chainRequired := true
	canonicalPrefix := ""

	if cleanPath != "" {
		segs, err := parsePath(cleanPath)
		if err != nil {
			return CatalogBodyPath{}, err
		}
		for _, seg := range segs {
			resolved := resolveSchema(current, defs)
			if resolved == nil {
				return CatalogBodyPath{}, WithUsageDetail(fmt.Errorf("body path %q not found", cleanPath), fmt.Sprintf("body path %q not found in request body schema", cleanPath))
			}
			if seg.key == "" && seg.idx >= 0 {
				item, ok := resolveArraySchema(resolved, defs)
				if !ok {
					return CatalogBodyPath{}, WithUsageDetail(fmt.Errorf("body path %q not found", cleanPath), fmt.Sprintf("body path %q is not an array", cleanPath))
				}
				canonicalPrefix += fmt.Sprintf("[%d]", seg.idx)
				current = item
				currentRef = schemaRefName(item)
				continue
			}
			if item, ok := resolveArraySchema(resolved, defs); ok {
				if !strings.HasSuffix(canonicalPrefix, "]") {
					canonicalPrefix += "[0]"
				}
				resolved = resolveSchema(item, defs)
			}
			if resolved == nil {
				return CatalogBodyPath{}, WithUsageDetail(fmt.Errorf("body path %q not found", cleanPath), fmt.Sprintf("body path %q not found in request body schema", cleanPath))
			}
			resolved = catalogObjectSchema(resolved, defs)
			properties := matchingSchemaProperties(resolved, seg.key)
			if len(properties) == 0 {
				return CatalogBodyPath{}, WithUsageDetail(fmt.Errorf("body path %q not found", cleanPath), fmt.Sprintf("body path %q not found in request body schema", cleanPath))
			}
			prop := properties[0]
			canonicalPrefix = joinBodyPath(canonicalPrefix, seg.key)
			currentRequired = chainRequired && slices.Contains(resolved.Required, seg.key)
			propResolved := resolveSchema(prop, defs)
			chainRequired = currentRequired && (propResolved == nil || !propResolved.Nullable)
			currentRef = schemaRefName(prop)
			if seg.idx >= 0 {
				item, ok := resolveArraySchema(prop, defs)
				if !ok {
					return CatalogBodyPath{}, WithUsageDetail(fmt.Errorf("body path %q not found", cleanPath), fmt.Sprintf("body path %q is not an array", cleanPath))
				}
				canonicalPrefix += fmt.Sprintf("[%d]", seg.idx)
				current = item
				currentRef = schemaRefName(item)
				continue
			}
			current = prop
			if item, ok := resolveArraySchema(prop, defs); ok && currentRef == "" {
				currentRef = schemaRefName(item)
			}
		}
	}

	resolved := resolveSchema(current, defs)
	if resolved == nil {
		return CatalogBodyPath{}, WithUsageDetail(fmt.Errorf("body path %q not found", cleanPath), fmt.Sprintf("body path %q not found in request body schema", cleanPath))
	}
	fieldOwner := resolved
	childPrefix := canonicalPrefix
	nodeType := bodyHelpSchemaKind(resolved, defs)
	if item, ok := resolveArraySchema(current, defs); ok {
		itemResolved := resolveSchema(item, defs)
		if itemResolved != nil {
			itemKind := bodyHelpSchemaKind(itemResolved, defs)
			if itemKind != "" {
				nodeType = itemKind + "[]"
			}
			if currentRef == "" {
				currentRef = schemaRefName(item)
			}
			fieldOwner = itemResolved
			if childPrefix == "" {
				childPrefix = "[0]"
			} else if !strings.HasSuffix(childPrefix, "]") {
				childPrefix += "[0]"
			}
		}
	}

	flagByPath := map[string]CatalogFlag{}
	for _, f := range entry.Flags {
		if f.Location == InBody || f.Location == InVariable {
			flagByPath[f.Name] = f
		}
	}
	bodyFlags := CatalogBodyFlags{File: "file", Set: "set", SetStr: "set-str"}
	if entry.Body.Flags != nil {
		bodyFlags = *entry.Body.Flags
	}

	fieldOwner = catalogObjectSchema(fieldOwner, defs)
	var fields []CatalogBodyPathField
	if fieldOwner != nil && len(fieldOwner.Properties) > 0 {
		for _, name := range slices.Sorted(maps.Keys(fieldOwner.Properties)) {
			rawChild := fieldOwner.Properties[name]
			if rawChild == nil {
				continue
			}
			fieldPath := joinBodyPath(childPrefix, name)
			childResolved := resolveSchema(rawChild, defs)
			childRef := schemaRefName(rawChild)
			childKind := bodyHelpSchemaKind(rawChild, defs)
			childTarget := fieldPath
			var childEnum []string
			hasFields := childResolved != nil && len(childResolved.Properties) > 0
			if childResolved != nil {
				childEnum = append([]string(nil), childResolved.Enum...)
			}
			if item, ok := resolveArraySchema(rawChild, defs); ok {
				itemResolved := resolveSchema(item, defs)
				if childRef == "" {
					childRef = schemaRefName(item)
				}
				childTarget += "[0]"
				if itemResolved != nil {
					itemKind := bodyHelpSchemaKind(itemResolved, defs)
					if itemKind != "" {
						childKind = itemKind + "[]"
					}
					if len(childEnum) == 0 {
						childEnum = append([]string(nil), itemResolved.Enum...)
					}
					hasFields = len(itemResolved.Properties) > 0
				}
			}
			flagSpec, hasFlag := flagByPath[fieldPath]
			if hasFlag && flagSpec.Hidden {
				continue
			}
			segments, segErr := parsePath(childTarget)
			sensitive := segErr == nil && sensitiveSchemaPathWithDefs(entry.Body.Schema, defs, segments)
			leafFormat := rawChild.Format
			if childResolved != nil && leafFormat == "" {
				leafFormat = childResolved.Format
			}
			if isSensitiveStringParam(ParamSpec{Name: name, Format: leafFormat, GoType: "string"}) {
				sensitive = true
			}
			if hasFlag && len(flagSpec.InputModes) > 0 {
				sensitive = true
			}
			setter := "--" + bodyFlags.File + " <path>"
			if !sensitive && segErr == nil && !strings.ContainsAny(name, ".[]= ") {
				if hasFlag && flagSpec.Flag != "" {
					setter = "--" + flagSpec.Flag
				} else {
					assignment := "'" + strings.ReplaceAll(childTarget, "'", "'\\''") + "=<value>'"
					switch strings.TrimSuffix(childKind, "[]") {
					case "string":
						setter = "--" + bodyFlags.SetStr + " " + assignment
					case "integer", "number", "boolean":
						setter = "--" + bodyFlags.Set + " " + assignment
					}
				}
			}
			nullable := rawChild.Nullable
			if childResolved != nil {
				nullable = nullable || childResolved.Nullable
			}
			fields = append(fields, CatalogBodyPathField{
				Name:      name,
				Path:      fieldPath,
				Type:      childKind,
				Ref:       childRef,
				Required:  slices.Contains(fieldOwner.Required, name),
				Nullable:  nullable,
				Enum:      childEnum,
				Flag:      flagSpec.Flag,
				Setter:    setter,
				Sensitive: sensitive,
				HasFields: hasFields,
			})
		}
	}
	return CatalogBodyPath{
		Command:  slices.Clone(entry.Path),
		BodyPath: cleanPath,
		Type:     nodeType,
		Ref:      currentRef,
		Required: currentRequired,
		Nullable: resolved.Nullable,
		Enum:     append([]string(nil), resolved.Enum...),
		Fields:   fields,
	}, nil
}

func schemaRefName(s *SchemaSpec) string {
	for s != nil {
		if name := SchemaDefName(s.Ref); name != "" {
			return name
		}
		if s.Type == "" && len(s.Properties) == 0 && len(s.PatternProperties) == 0 && s.Not == nil && s.Items == nil && len(s.AllOf) == 1 {
			s = s.AllOf[0]
			continue
		}
		break
	}
	return ""
}

func catalogCommandFromAnnotation(cmd *cobra.Command, path []string) (CatalogCommand, bool) {
	if cmd == nil || cmd.Annotations == nil {
		return CatalogCommand{}, false
	}
	raw := cmd.Annotations[catalogCommandAnnotation]
	if raw == "" {
		return CatalogCommand{}, false
	}
	var entry CatalogCommand
	if err := json.Unmarshal([]byte(raw), &entry); err != nil {
		return CatalogCommand{}, false
	}
	entry.Path = slices.Clone(path)
	return entry, true
}

func findChildCommand(parent *cobra.Command, name string) *cobra.Command {
	for _, child := range parent.Commands() {
		if child.Name() == name || child.HasAlias(name) {
			return child
		}
	}
	return nil
}

func visibleCatalogFlags(flags []CatalogFlag) []CatalogFlag {
	out := make([]CatalogFlag, 0, len(flags))
	for _, flag := range flags {
		if !flag.Hidden {
			out = append(out, flag)
		}
	}
	return out
}
