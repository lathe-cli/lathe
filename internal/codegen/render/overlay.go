package render

import (
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"strconv"
	"strings"

	"github.com/lathe-cli/lathe/internal/codegen/normalize"
	"github.com/lathe-cli/lathe/internal/overlay"
	"github.com/lathe-cli/lathe/pkg/runtime"
)

func MergeOverlay(specs []runtime.CommandSpec, overrides map[string]overlay.Override) ([]runtime.CommandSpec, error) {
	return MergeOverlayModule(specs, overlay.Module{Commands: overrides})
}

func MergeOverlayModule(specs []runtime.CommandSpec, mod overlay.Module) ([]runtime.CommandSpec, error) {
	merged, err := mergeOverlaySpecs(specs, mod)
	if err != nil {
		return nil, err
	}
	if err := validateParamFlags(merged); err != nil {
		return nil, err
	}
	descriptions := make(map[string]string, len(specs))
	for _, spec := range specs {
		descriptions[spec.Group] = spec.GroupShort
	}
	for i := range merged {
		merged[i].GroupShort = descriptions[merged[i].Group]
	}
	applyRuntimeSchemaBindings(specs, merged, mod)
	applyGroupOverrides(merged, mod.Groups)
	if err := validateGroupOverrides(merged, mod.Groups); err != nil {
		return nil, err
	}
	return merged, nil
}

func mergeOverlaySpecs(specs []runtime.CommandSpec, mod overlay.Module) ([]runtime.CommandSpec, error) {
	var merged []runtime.CommandSpec
	var overrides []overlay.Override
	var matched []bool
	var matchedLegacyUses []string
	legacyUses := legacyOverlayUses(specs)
	for key, override := range mod.Commands {
		count := 0
		for i, spec := range specs {
			_, ok := commandOverride(overlay.Module{Commands: map[string]overlay.Override{key: override}}, spec, legacyUses[i])
			if ok {
				count++
			}
		}
		if override.Group != "" && strings.TrimSpace(override.Group) == "" {
			return nil, fmt.Errorf("command group must not be blank")
		}
		if override.Group != "" {
			first := strings.Fields(override.Group)[0]
			if strings.Contains(override.Group, "/") || first == "." || first == ".." || strings.HasPrefix(first, "-") {
				if err := runtime.ValidateGroupPath(override.Group); err != nil {
					return nil, err
				}
			}
		}
		if count == 0 {
			return nil, fmt.Errorf("overlay command %q matches no operations", key)
		}
	}
	for i, s := range specs {
		o, ok := commandOverride(mod, s, legacyUses[i])
		if ok && o.Ignore {
			continue
		}
		cs := cloneCommandSpec(s)
		merged = append(merged, cs)
		overrides = append(overrides, o)
		matched = append(matched, ok)
		matchedLegacyUses = append(matchedLegacyUses, legacyUses[i])
	}
	disambiguateUse(merged)
	for i := range merged {
		applyBulkDefaults(&merged[i], mod.Defaults, matchedLegacyUses[i])
		effective := effectiveCommandDefaults(merged[i], mod.Defaults, matchedLegacyUses[i])
		if matched[i] {
			effective = mergeCommandOverrideWithDefaults(effective, overrides[i])
		}
		if err := validateMutationOverride(effective); err != nil {
			return nil, fmt.Errorf("command %q: %w", merged[i].Use, err)
		}
		if effective.Mutation != "" {
			merged[i].Mutation = effective.Mutation
		}
		explicitFlags := matched[i] && overrides[i].Body != nil && overrides[i].Body.Flags.Set
		if err := applyBodyFlags(&merged[i], effective, explicitFlags); err != nil {
			return nil, fmt.Errorf("command %q body.flags: %w", merged[i].Use, err)
		}
		if matched[i] {
			if err := validateArguments(merged[i], overrides[i].Params); err != nil {
				return nil, fmt.Errorf("command %q: %w", merged[i].Use, err)
			}
			if err := applyCommandOverride(&merged[i], overrides[i], mod.Formats); err != nil {
				return nil, fmt.Errorf("command %q: %w", merged[i].Use, err)
			}
			preserveExistingFlags(&merged[i], effective, overrides[i])
		}
		explicitEmpty := matched[i] && overrides[i].Body != nil && overrides[i].Body.EmptyObject != nil
		if err := applyBodyEmptyObject(&merged[i], effective, explicitEmpty); err != nil {
			return nil, fmt.Errorf("command %q body.empty_object: %w", merged[i].Use, err)
		}
	}
	for _, spec := range merged {
		for _, param := range spec.Params {
			if r := param.Resolve; r != nil {
				source, count := operationByID(merged, r.OperationID)
				if count != 1 || r.OperationID == "" {
					return nil, fmt.Errorf("resolve operation_id %q is missing or ambiguous", r.OperationID)
				}
				r.Operation = *source
				if err := r.Validate(spec, param); err != nil {
					return nil, fmt.Errorf("command %q param %q: %w", spec.Use, param.Name, err)
				}
			}
		}
	}
	if err := validateOverlayCommandNames(merged); err != nil {
		return nil, err
	}
	return merged, nil
}

func validateOverlayCommandNames(specs []runtime.CommandSpec) error {
	seen := map[string]int{}
	for i, spec := range specs {
		for _, raw := range append([]string{spec.Use}, spec.Aliases...) {
			key := strings.Join(spec.GroupSegments(), " ") + " " + commandUseName(raw)
			if previous, ok := seen[key]; ok && previous != i {
				return fmt.Errorf("command path or alias %q conflicts between %q and %q", key, specs[previous].Use, spec.Use)
			}
			seen[key] = i
		}
	}
	return nil
}

func legacyOverlayUses(specs []runtime.CommandSpec) []string {
	legacy := append([]runtime.CommandSpec(nil), specs...)
	disambiguateUse(legacy)
	uses := make([]string, len(legacy))
	for i := range legacy {
		uses[i] = legacy[i].Use
	}
	return uses
}

func commandOverride(mod overlay.Module, spec runtime.CommandSpec, legacyUse string) (overlay.Override, bool) {
	if legacyUse != spec.Use {
		if override, ok := mod.Commands[legacyUse]; ok && overrideMatches(spec, override) {
			return override, true
		}
		override, ok := mod.Commands[spec.Use]
		if !ok || override.Match.Method == "" && override.Match.Path == "" {
			return overlay.Override{}, false
		}
		return override, overrideMatches(spec, override)
	}
	override, ok := mod.Commands[spec.Use]
	return override, ok && overrideMatches(spec, override)
}

func disambiguateUse(specs []runtime.CommandSpec) {
	used := map[string]bool{}
	for i := range specs {
		key := specs[i].Group + "\x00" + specs[i].Use
		if !used[key] {
			used[key] = true
			continue
		}
		base := specs[i].Use
		for n := 2; ; n++ {
			candidate := base + "-" + strconv.Itoa(n)
			key = specs[i].Group + "\x00" + candidate
			if !used[key] {
				specs[i].Use = candidate
				used[key] = true
				break
			}
		}
	}
}

func applyGroupOverrides(specs []runtime.CommandSpec, groups map[string]overlay.GroupOverride) {
	for i := range specs {
		specs[i].GroupDescriptions = map[string]string{}
		for prefix, group := range groups {
			if prefix == specs[i].Group {
				specs[i].GroupShort = group.Short
			}
			if len(specs[i].GroupSegments()) > 1 && strings.HasPrefix(specs[i].Group, prefix+"/") {
				specs[i].GroupDescriptions[prefix] = group.Short
			}
		}
		if len(specs[i].GroupDescriptions) == 0 {
			specs[i].GroupDescriptions = nil
		}
	}
}

func overrideMatches(spec runtime.CommandSpec, override overlay.Override) bool {
	if override.Match.Method != "" && !strings.EqualFold(override.Match.Method, spec.Method) {
		return false
	}
	if override.Match.Path != "" && override.Match.Path != spec.PathTpl {
		return false
	}
	return true
}

func cloneCommandSpec(spec runtime.CommandSpec) runtime.CommandSpec {
	cloned := spec
	cloned.GroupPath = append([]string(nil), spec.GroupPath...)
	cloned.GroupDescriptions = maps.Clone(spec.GroupDescriptions)
	cloned.Aliases = append([]string(nil), spec.Aliases...)
	cloned.Examples = append([]runtime.CommandExample(nil), spec.Examples...)
	for i := range cloned.Examples {
		cloned.Examples[i].FollowUpCommands = append([]string(nil), spec.Examples[i].FollowUpCommands...)
	}
	cloned.Shortcuts = append([]runtime.CommandShortcut(nil), spec.Shortcuts...)
	for i := range cloned.Shortcuts {
		cloned.Shortcuts[i].Params = copyStringMap(spec.Shortcuts[i].Params)
	}
	cloned.Notes = append([]string(nil), spec.Notes...)
	cloned.Prerequisites = append([]string(nil), spec.Prerequisites...)
	cloned.KnownErrors = append([]runtime.KnownError(nil), spec.KnownErrors...)
	cloned.SearchTerms = append([]string(nil), spec.SearchTerms...)
	if spec.SetContext != nil {
		setContext := *spec.SetContext
		cloned.SetContext = &setContext
	}
	cloned.Params = append([]runtime.ParamSpec(nil), spec.Params...)
	for i := range cloned.Params {
		cloned.Params[i].Aliases = append([]string(nil), spec.Params[i].Aliases...)
		cloned.Params[i].Enum = append([]string(nil), spec.Params[i].Enum...)
		cloned.Params[i].ItemEnum = append([]string(nil), spec.Params[i].ItemEnum...)
	}
	if spec.RequestBody != nil {
		body := *spec.RequestBody
		if spec.RequestBody.RuntimeSchema != nil {
			runtimeSchema := *spec.RequestBody.RuntimeSchema
			runtimeSchema.Params = copyStringMap(spec.RequestBody.RuntimeSchema.Params)
			body.RuntimeSchema = &runtimeSchema
		}
		cloned.RequestBody = &body
	}
	if spec.Output.Streaming != nil {
		streaming := *spec.Output.Streaming
		cloned.Output.Streaming = &streaming
	}
	return cloned
}

func applyBulkDefaults(spec *runtime.CommandSpec, defaults overlay.Defaults, legacyUse string) {
	if defaults.Pagination == nil || !matchesAny(defaults.Pagination.MatchCommands, spec.Use) && !matchesAny(defaults.Pagination.MatchCommands, legacyUse) {
		return
	}
	for i := range spec.Params {
		if spec.Params[i].Default != "" {
			continue
		}
		if value, ok := defaults.Pagination.Params[spec.Params[i].Name]; ok {
			spec.Params[i].Default = value
		}
	}
}

func matchesAny(patterns []string, value string) bool {
	for _, pattern := range patterns {
		if pattern == "" {
			continue
		}
		matched, err := path.Match(pattern, value)
		if err == nil && matched {
			return true
		}
	}
	return false
}

func effectiveCommandDefaults(spec runtime.CommandSpec, defaults overlay.Defaults, legacyUse string) overlay.Override {
	var out overlay.Override
	for _, rule := range defaults.Commands {
		if !commandMatchesPatterns(spec, legacyUse, rule.MatchCommands) {
			continue
		}
		if rule.Mutation != "" {
			out.Mutation = rule.Mutation
		}
		if rule.Body != nil {
			if out.Body == nil {
				out.Body = &overlay.BodyOverride{}
			}
			if rule.Body.Flags.Set {
				out.Body.Flags = rule.Body.Flags
			}
			if rule.Body.EmptyObject != nil {
				v := *rule.Body.EmptyObject
				out.Body.EmptyObject = &v
			}
		}
	}
	return out
}

func mergeCommandOverrideWithDefaults(base, override overlay.Override) overlay.Override {
	out := base
	if override.Mutation != "" {
		out.Mutation = override.Mutation
	}
	if override.Body != nil {
		if out.Body == nil {
			out.Body = &overlay.BodyOverride{}
		}
		if override.Body.Flags.Set {
			out.Body.Flags = override.Body.Flags
		}
		if override.Body.EmptyObject != nil {
			v := *override.Body.EmptyObject
			out.Body.EmptyObject = &v
		}
		if override.Body.RuntimeSchema != nil {
			out.Body.RuntimeSchema = override.Body.RuntimeSchema
		}
	}
	return out
}

func commandMatchesPatterns(spec runtime.CommandSpec, legacyUse string, patterns []string) bool {
	if matchesAny(patterns, spec.Use) || matchesAny(patterns, legacyUse) {
		return true
	}
	if spec.OperationID != "" && matchesAny(patterns, spec.OperationID) {
		return true
	}
	segs := append(spec.GroupSegments(), spec.Use)
	if len(segs) > 1 {
		if matchesAny(patterns, strings.Join(segs, "/")) || matchesAny(patterns, strings.Join(segs, " ")) {
			return true
		}
	}
	return false
}

func applyBodyFlags(spec *runtime.CommandSpec, override overlay.Override, explicit bool) error {
	if override.Body == nil || !override.Body.Flags.Enabled {
		return nil
	}
	params, setOnly, err := normalize.ExpandJSONBodyFlagsWithPaths(*spec, override.Body.Flags.Paths)
	if err != nil {
		if !explicit && len(override.Body.Flags.Paths) == 0 {
			return nil
		}
		return err
	}
	spec.Params = append(spec.Params, params...)
	spec.RequestBody.SetOnlyFields = setOnly
	return nil
}

func applyBodyEmptyObject(spec *runtime.CommandSpec, override overlay.Override, explicit bool) error {
	if override.Body == nil || override.Body.EmptyObject == nil || !*override.Body.EmptyObject {
		return nil
	}
	if err := validateBodyEmptyObject(*spec); err != nil {
		if !explicit {
			return nil
		}
		return err
	}
	spec.RequestBody.EmptyObject = true
	return nil
}

func preserveExistingFlags(spec *runtime.CommandSpec, effective, override overlay.Override) {
	if effective.Body == nil || !effective.Body.Flags.Enabled || runtime.ValidateParamFlags(spec.Params) == nil {
		return
	}
	var fixed, nested []runtime.ParamSpec
	for _, p := range spec.Params {
		_, byName := override.Params[p.Name]
		_, byKey := override.Params[p.Key()]
		_, byFlag := override.Params[p.Flag]
		if p.NestedBody && !byName && !byKey && !byFlag {
			nested = append(nested, p)
		} else {
			fixed = append(fixed, p)
		}
	}
	if runtime.ValidateParamFlags(fixed) != nil {
		return
	}
	for _, p := range nested {
		if runtime.ValidateParamFlags(append(fixed, p)) != nil {
			spec.RequestBody.SetOnlyFields = append(spec.RequestBody.SetOnlyFields, p.Name)
			continue
		}
		fixed = append(fixed, p)
	}
	spec.Params = fixed
}

func setString(dst *string, value string) {
	if value != "" {
		*dst = value
	}
}

func applyCommandOverride(spec *runtime.CommandSpec, override overlay.Override, formats map[string]overlay.ColumnFormatOverride) error {
	setString(&spec.Use, override.Use)
	setString(&spec.Short, override.Short)
	setString(&spec.Long, override.Long)
	setString(&spec.Example, override.Example)
	if len(override.Examples) > 0 {
		spec.Examples = make([]runtime.CommandExample, 0, len(override.Examples))
		for _, example := range override.Examples {
			spec.Examples = append(spec.Examples, runtimeCommandExample(example))
		}
	}
	if len(override.Notes) > 0 {
		spec.Notes = append([]string(nil), override.Notes...)
	}
	if len(override.Prerequisites) > 0 {
		spec.Prerequisites = append([]string(nil), override.Prerequisites...)
	}
	if len(override.KnownErrors) > 0 {
		spec.KnownErrors = make([]runtime.KnownError, 0, len(override.KnownErrors))
		for _, ke := range override.KnownErrors {
			spec.KnownErrors = append(spec.KnownErrors, runtime.KnownError(ke))
		}
	}
	setString(&spec.Mutation, override.Mutation)
	if len(override.SearchTerms) > 0 {
		spec.SearchTerms = append([]string(nil), override.SearchTerms...)
	}
	if len(override.Aliases) > 0 {
		spec.Aliases = append(spec.Aliases, override.Aliases...)
	}
	for _, shortcut := range override.Shortcuts {
		raw, err := shortcutBody(shortcut.Body)
		if err != nil {
			return fmt.Errorf("shortcut %q: %w", shortcut.Use, err)
		}
		spec.Shortcuts = append(spec.Shortcuts, runtime.CommandShortcut{Scope: shortcut.Scope, Body: raw,
			Use:    shortcut.Use,
			Params: copyStringMap(shortcut.Params),
		})
	}
	setString(&spec.Group, override.Group)
	if override.Group != "" {
		if strings.Contains(override.Group, "/") {
			spec.GroupPath = strings.Split(strings.ToLower(override.Group), "/")
		} else {
			spec.GroupPath = strings.Fields(strings.ToLower(override.Group))[:1]
		}
	}
	if override.Hidden != nil {
		spec.Hidden = *override.Hidden
	}
	params := append([]runtime.ParamSpec(nil), spec.Params...)
	for key, po := range override.Params {
		j, count := paramByNameOrFlag(params, key)
		if count != 1 {
			continue
		}
		setString(&spec.Params[j].Flag, po.Flag)
		setString(&spec.Params[j].Argument, po.Argument)
		setString(&spec.Params[j].Help, po.Help)
		if r := po.Resolve; r != nil {
			p := &spec.Params[j]
			p.Resolve = &runtime.ResolutionSpec{Lookup: runtime.Lookup(*r)}
			p.Help = strings.TrimSpace(p.Help)
			if p.Help != "" {
				p.Help = strings.TrimSuffix(p.Help, ".") + ". "
			}
			p.Help += "Use name:<name> to look up an ID. Preview skips the lookup."
		}
		spec.Params[j].Required = spec.Params[j].Required || po.Required
		setString(&spec.Params[j].Default, po.Default)
		spec.Params[j].Deprecated = spec.Params[j].Deprecated || po.Deprecated
		spec.Params[j].Hidden = spec.Params[j].Hidden || po.Hidden
		setString(&spec.Params[j].Context, po.Context)
	}

	if override.Context != nil && override.Context.SetOnSuccess != nil {
		set := override.Context.SetOnSuccess
		spec.SetContext = &runtime.ContextSetHint{Name: set.Name, Param: set.FromParam}
	}
	if override.Output != nil && len(override.Output.DefaultColumns) > 0 {
		spec.Output.DefaultColumns = append([]string(nil), override.Output.DefaultColumns...)
	}
	if override.Output != nil && len(override.Output.ColumnLabels) > 0 {
		spec.Output.ColumnLabels = copyStringMap(override.Output.ColumnLabels)
	}
	if override.Output != nil && len(override.Output.ColumnFormats) > 0 {
		spec.Output.ColumnFormats = make(map[string]runtime.ColumnFormat, len(override.Output.ColumnFormats))
		for path, format := range override.Output.ColumnFormats {
			compiled, err := resolveColumnFormatOverride(format, formats, map[string]bool{})
			if err != nil {
				return fmt.Errorf("output: column format %q: %w", path, err)
			}
			spec.Output.ColumnFormats[path] = compiled
		}
	}
	if override.Output != nil && len(override.Output.ColumnAlignments) > 0 {
		spec.Output.ColumnAlignments = copyStringMap(override.Output.ColumnAlignments)
	}
	if override.Output != nil && override.Output.Streaming != nil {
		stream := override.Output.Streaming
		collect := stream.Collect
		policy := &runtime.StreamPolicy{DataFormat: stream.Data, EventNamePath: stream.EventNamePath}
		if collect != nil {
			policy.Collect = &runtime.StreamCollectHint{
				RequireStop: collect.RequireStop,
				StopEvents:  append([]string(nil), collect.StopEvents...),
				PauseEvents: append([]string(nil), collect.PauseEvents...),
				ErrorEvents: append([]string(nil), collect.ErrorEvents...),
				Fields:      make([]runtime.StreamFieldRule, 0, len(collect.Fields)),
			}
			for _, field := range collect.Fields {
				policy.Collect.Fields = append(policy.Collect.Fields, runtime.StreamFieldRule{
					Events: append([]string(nil), field.Events...), From: field.From, Value: field.Value, To: field.To, Reduce: field.Reduce,
				})
			}
		}
		if stream.Live != nil {
			policy.Live = &runtime.StreamLiveHint{Events: append([]string(nil), stream.Live.Events...), From: stream.Live.From}
		}
		spec.Output.Streaming.Policy = policy
	}
	return nil
}

func runtimeCommandExample(example overlay.Example) runtime.CommandExample {
	var bodyShape json.RawMessage
	if len(example.BodyShape) > 0 {
		bodyShape, _ = json.Marshal(example.BodyShape)
	}
	out := runtime.CommandExample{
		Summary:          example.Summary,
		Command:          example.Command,
		BodyShape:        bodyShape,
		FollowUpCommands: append([]string(nil), example.FollowUpCommands...),
	}
	if example.OutputHints.IDPath != "" || example.OutputHints.ListPath != "" {
		out.OutputHints = &runtime.ExampleOutputHints{
			IDPath:   example.OutputHints.IDPath,
			ListPath: example.OutputHints.ListPath,
		}
	}
	return out
}

func copyStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	return maps.Clone(in)
}
