package render

import (
	"fmt"
	"maps"
	"mime"
	"path"
	"slices"
	"strings"

	"github.com/lathe-cli/lathe/internal/codegen/normalize"
	"github.com/lathe-cli/lathe/internal/overlay"
	"github.com/lathe-cli/lathe/pkg/runtime"
)

func ValidateOverlayModule(specs []runtime.CommandSpec, mod overlay.Module) error {
	if err := validateModuleFormats(mod.Formats); err != nil {
		return err
	}
	if err := validateCommandDefaults(mod.Defaults.Commands); err != nil {
		return err
	}
	legacyUses := legacyOverlayUses(specs)
	for i, spec := range specs {
		override, ok := commandOverride(mod, spec, legacyUses[i])
		if ok && override.Output != nil {
			if err := validateDefaultColumnsOverride(override.Output.DefaultColumns); err != nil {
				return fmt.Errorf("command %q output: %w", spec.Use, err)
			}
			columns := spec.Output.DefaultColumns
			if len(override.Output.DefaultColumns) > 0 {
				columns = override.Output.DefaultColumns
			}
			if err := validateColumnLabelsOverride(columns, override.Output.ColumnLabels); err != nil {
				return fmt.Errorf("command %q output: %w", spec.Use, err)
			}
			if err := validateColumnFormatsOverride(columns, override.Output.ColumnFormats, mod.Formats); err != nil {
				return fmt.Errorf("command %q output: %w", spec.Use, err)
			}
			if err := validateColumnAlignmentsOverride(columns, override.Output.ColumnAlignments); err != nil {
				return fmt.Errorf("command %q output: %w", spec.Use, err)
			}
		}
		if ok && override.Output != nil && override.Output.Streaming != nil {
			if err := validateStreamingOverride(spec, *override.Output.Streaming); err != nil {
				return fmt.Errorf("command %q stream policy: %w", spec.Use, err)
			}
		}
		effective, _ := effectiveCommandDefaults(spec, mod.Defaults, legacyUses[i])
		if ok {
			if override.Ignore {
				continue
			}
			effective = mergeCommandOverrideWithDefaults(effective, override)
		}
		explicitFlags := ok && override.Body != nil && override.Body.Flags.Set
		if explicitFlags && effective.Body != nil && effective.Body.Flags.Enabled {
			if _, _, err := normalize.ExpandJSONBodyFlagsWithPaths(spec, effective.Body.Flags.Paths); err != nil {
				return fmt.Errorf("command %q body.flags: %w", spec.Use, err)
			}
		}
	}
	merged, err := mergeOverlaySpecs(specs, mod)
	if err != nil {
		return err
	}
	if err := validateParamFlags(merged); err != nil {
		return err
	}
	if err := validateGroupOverrides(merged, mod.Groups); err != nil {
		return err
	}
	return validateRuntimeSchemaBindings(specs, merged, mod)
}

func validateParamFlags(specs []runtime.CommandSpec) error {
	for _, spec := range specs {
		if err := normalize.ValidateJSONBodyFlagParams(spec); err != nil {
			return fmt.Errorf("command %q body.flags: %w", spec.Use, err)
		}
		if err := normalize.ValidateReservedParamFlags(spec); err != nil {
			return fmt.Errorf("command %q: %w", spec.Use, err)
		}
	}
	return nil
}

func validateGroupOverrides(specs []runtime.CommandSpec, groups map[string]overlay.GroupOverride) error {
	known := make(map[string]bool, len(specs))
	for _, spec := range specs {
		known[spec.Group] = true
		if len(spec.GroupSegments()) > 1 {
			parts := strings.Split(spec.Group, "/")
			for i := range parts {
				known[strings.Join(parts[:i+1], "/")] = true
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(groups)) {
		group := groups[name]
		if !known[name] {
			return fmt.Errorf("group %q does not exist after command overrides", name)
		}
		if group.Short == "" || strings.TrimSpace(group.Short) != group.Short || strings.ContainsAny(group.Short, "\r\n") {
			return fmt.Errorf("group %q short must be one non-empty trimmed line", name)
		}
	}
	return nil
}

func validateArguments(spec runtime.CommandSpec, overrides map[string]overlay.ParamOverride) error {
	seenNames := map[string]bool{}
	for _, paramName := range slices.Sorted(maps.Keys(overrides)) {
		override := overrides[paramName]
		_, matches := paramByNameOrFlag(spec.Params, paramName)
		if matches == 0 {
			return fmt.Errorf("parameter %q does not exist", paramName)
		}
		if matches > 1 {
			return fmt.Errorf("parameter %q is ambiguous; use in:name", paramName)
		}
		if override.Argument == "" {
			continue
		}

		if !validArgumentName(override.Argument) {
			return fmt.Errorf("argument name %q must contain only letters, digits, dots, underscores, or hyphens", override.Argument)
		}
		if seenNames[override.Argument] {
			return fmt.Errorf("argument name %q is mapped more than once", override.Argument)
		}
		seenNames[override.Argument] = true
	}
	return nil
}

func validArgumentName(name string) bool {
	if name == "" {
		return false
	}
	for _, r := range name {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' {
			continue
		}
		return false
	}
	return true
}

func validateDefaultColumnsOverride(columns []string) error {
	seen := map[string]bool{}
	for i, column := range columns {
		if column == "" || strings.TrimSpace(column) != column {
			return fmt.Errorf("default_columns[%d] must be a non-empty trimmed path", i)
		}
		for _, part := range strings.Split(column, ".") {
			if strings.TrimSpace(part) == "" {
				return fmt.Errorf("default_columns[%d] contains an empty path segment", i)
			}
		}
		if seen[column] {
			return fmt.Errorf("default column %q is duplicated", column)
		}
		seen[column] = true
	}
	return nil
}

func validateColumnLabelsOverride(columns []string, labels map[string]string) error {
	known := make(map[string]bool, len(columns))
	for _, column := range columns {
		known[column] = true
	}
	for _, path := range slices.Sorted(maps.Keys(labels)) {
		label := labels[path]
		if !known[path] {
			return fmt.Errorf("column label %q does not match a default column", path)
		}
		if label == "" || strings.TrimSpace(label) != label || strings.ContainsAny(label, "\t\v\f\r\n") {
			return fmt.Errorf("column label %q must be non-empty, trimmed, and single-line", path)
		}
	}
	return nil
}

func validateModuleFormats(formats map[string]overlay.ColumnFormatOverride) error {
	for _, name := range slices.Sorted(maps.Keys(formats)) {
		if name == "" || strings.TrimSpace(name) != name {
			return fmt.Errorf("format %q must be a non-empty trimmed name", name)
		}
		if _, builtin := runtime.ColumnFormatPreset(name); builtin {
			return fmt.Errorf("format %q collides with a built-in preset", name)
		}
		if _, err := resolveColumnFormatOverride(formats[name], formats, map[string]bool{name: true}); err != nil {
			return fmt.Errorf("format %q: %w", name, err)
		}
	}
	return nil
}

func validateCommandDefaults(rules []overlay.CommandDefaultsOverride) error {
	for i, rule := range rules {
		if len(rule.MatchCommands) == 0 {
			return fmt.Errorf("defaults.commands[%d]: match_commands must not be empty", i)
		}
		for j, pat := range rule.MatchCommands {
			if pat == "" || strings.TrimSpace(pat) != pat {
				return fmt.Errorf("defaults.commands[%d].match_commands[%d] must be a non-empty trimmed pattern", i, j)
			}
			if _, err := path.Match(pat, ""); err != nil {
				return fmt.Errorf("defaults.commands[%d].match_commands[%d] %q: %w", i, j, pat, err)
			}
		}
		if err := validateMutationOverride(overlay.Override{Mutation: rule.Mutation}); err != nil {
			return fmt.Errorf("defaults.commands[%d]: %w", i, err)
		}
		if rule.Body != nil && rule.Body.RuntimeSchema != nil {
			return fmt.Errorf("defaults.commands[%d]: body.runtime_schema is only supported on individual commands", i)
		}
		if rule.Body != nil && rule.Body.Flags.Enabled {
			for j, pat := range rule.Body.Flags.Paths {
				if _, err := path.Match(strings.ReplaceAll(pat, ".", "/"), ""); err != nil {
					return fmt.Errorf("defaults.commands[%d].body.flags[%d] %q: %w", i, j, pat, err)
				}
			}
		}
		if rule.Mutation == runtime.MutationWrite && rule.Body != nil && rule.Body.EmptyObject != nil && *rule.Body.EmptyObject {
			return fmt.Errorf("defaults.commands[%d]: body.empty_object requires mutation: read", i)
		}
	}
	return nil
}

func validateBodyEmptyObject(spec runtime.CommandSpec) error {
	effectiveMutation := spec.Mutation
	if effectiveMutation == "" {
		switch strings.ToUpper(spec.Method) {
		case "GET", "HEAD", "OPTIONS":
			effectiveMutation = runtime.MutationRead
		default:
			effectiveMutation = runtime.MutationWrite
		}
	}
	if effectiveMutation != runtime.MutationRead {
		return fmt.Errorf("requires mutation: read (got %q)", effectiveMutation)
	}
	if spec.RequestBody == nil {
		return fmt.Errorf("command has no request body")
	}
	if spec.RequestBody.Template != "" {
		return fmt.Errorf("not supported on templated request bodies")
	}
	mediaType := strings.TrimSpace(spec.RequestBody.MediaType)
	if mediaType != "" {
		mt, _, err := mime.ParseMediaType(mediaType)
		if err != nil {
			return fmt.Errorf("invalid media type %q: %w", mediaType, err)
		}
		mediaType = strings.ToLower(mt)
	}
	if mediaType != "" && mediaType != "application/json" && !strings.HasSuffix(mediaType, "+json") {
		return fmt.Errorf("requires a JSON request body (got %q)", spec.RequestBody.MediaType)
	}
	schema := runtime.ResolveSchema(spec.RequestBody.Schema, spec.RequestBody.Defs)
	if schema == nil {
		return fmt.Errorf("requires a compiled JSON object body schema")
	}
	if schema.Type != "" && schema.Type != "object" {
		return fmt.Errorf("requires an object body schema (got %q)", schema.Type)
	}
	if req := schemaRequiredFields(spec.RequestBody.Schema, spec.RequestBody.Defs); len(req) > 0 {
		return fmt.Errorf("body schema has required fields: %s", strings.Join(req, ", "))
	}
	for _, p := range spec.Params {
		if p.In == runtime.InBody && p.Required && p.Default == "" {
			return fmt.Errorf("body parameter %q is required without a default", p.Name)
		}
	}
	return nil
}

func schemaRequiredFields(schema *runtime.SchemaSpec, defs map[string]*runtime.SchemaSpec) []string {
	seen := map[string]bool{}
	visitedNodes := map[*runtime.SchemaSpec]bool{}
	visitedRefs := map[string]bool{}
	var walk func(*runtime.SchemaSpec)
	walk = func(s *runtime.SchemaSpec) {
		if s == nil || visitedNodes[s] {
			return
		}
		visitedNodes[s] = true
		if ref := runtime.SchemaDefName(s.Ref); ref != "" {
			if !visitedRefs[ref] {
				visitedRefs[ref] = true
				walk(defs[ref])
			}
		}
		for _, name := range s.Required {
			seen[name] = true
		}
		for _, child := range s.AllOf {
			walk(child)
		}
	}
	walk(schema)
	return slices.Sorted(maps.Keys(seen))
}

func validateColumnFormatsOverride(columns []string, formats map[string]overlay.ColumnFormatOverride, moduleFormats map[string]overlay.ColumnFormatOverride) error {
	known := make(map[string]bool, len(columns))
	for _, column := range columns {
		known[column] = true
	}
	for _, path := range slices.Sorted(maps.Keys(formats)) {
		if !known[path] {
			return fmt.Errorf("column format %q does not match a default column", path)
		}
		if _, err := resolveColumnFormatOverride(formats[path], moduleFormats, map[string]bool{}); err != nil {
			return fmt.Errorf("column format %q %w", path, err)
		}
	}
	return nil
}

func resolveColumnFormatOverride(format overlay.ColumnFormatOverride, moduleFormats map[string]overlay.ColumnFormatOverride, visiting map[string]bool) (runtime.ColumnFormat, error) {
	var out runtime.ColumnFormat
	if format.Preset != "" {
		if builtin, ok := runtime.ColumnFormatPreset(format.Preset); ok {
			out = builtin
		} else if named, ok := moduleFormats[format.Preset]; ok {
			if visiting[format.Preset] {
				return runtime.ColumnFormat{}, fmt.Errorf("preset %q contains a cycle", format.Preset)
			}
			visiting[format.Preset] = true
			resolved, err := resolveColumnFormatOverride(named, moduleFormats, visiting)
			delete(visiting, format.Preset)
			if err != nil {
				return runtime.ColumnFormat{}, err
			}
			out = resolved
		} else {
			return runtime.ColumnFormat{}, fmt.Errorf("unknown preset %q", format.Preset)
		}
	}
	if format.Kind != "" {
		out.Kind = format.Kind
	}
	if format.Currency != "" {
		out.Currency = format.Currency
	}
	if format.Unit != "" {
		out.Unit = format.Unit
	}
	if len(format.Units) > 0 {
		out.Units = append([]string(nil), format.Units...)
	}
	if format.Base != 0 {
		out.Base = format.Base
	}
	if format.SourceScale != 0 {
		out.SourceScale = format.SourceScale
	}
	if format.Grouping {
		out.Grouping = true
	}
	if format.MinFractionDigits != 0 {
		out.MinFractionDigits = format.MinFractionDigits
	}
	if format.MaxFractionDigits != 0 {
		out.MaxFractionDigits = format.MaxFractionDigits
	}
	if format.Precision != nil {
		if *format.Precision < 0 || *format.Precision > 18 {
			return runtime.ColumnFormat{}, fmt.Errorf("precision must be between 0 and 18")
		}
		out.MaxFractionDigits = *format.Precision
		if out.MinFractionDigits > out.MaxFractionDigits {
			out.MinFractionDigits = out.MaxFractionDigits
		}
	}
	if out.Kind == "count" {
		if out.Currency != "" || out.Unit != "" || len(out.Units) > 0 || out.Base != 0 || out.SourceScale != 0 || out.Grouping || out.MinFractionDigits != 0 || out.MaxFractionDigits != 0 || format.Precision != nil {
			return runtime.ColumnFormat{}, fmt.Errorf("count cannot use currency or number options")
		}
		return out, nil
	}
	if out.Kind == "scaled_number" && format.Preset == "" && format.Precision == nil && format.MaxFractionDigits == 0 && format.MinFractionDigits == 0 {
		out.MaxFractionDigits = 2
	}
	switch out.Kind {
	case "currency":
		if out.Unit != "" || len(out.Units) > 0 || out.Base != 0 || format.Precision != nil {
			return runtime.ColumnFormat{}, fmt.Errorf("currency cannot use unit, units, base, or precision")
		}
		if !validCurrencyCode(out.Currency) {
			return runtime.ColumnFormat{}, fmt.Errorf("currency must be a three-letter uppercase code")
		}
		if out.SourceScale < 0 || out.SourceScale > 18 {
			return runtime.ColumnFormat{}, fmt.Errorf("source_scale must be between 0 and 18")
		}
		if out.MinFractionDigits < 0 || out.MinFractionDigits > 18 {
			return runtime.ColumnFormat{}, fmt.Errorf("min_fraction_digits must be between 0 and 18")
		}
		if out.MaxFractionDigits < out.MinFractionDigits || out.MaxFractionDigits > 18 {
			return runtime.ColumnFormat{}, fmt.Errorf("max_fraction_digits must be between min_fraction_digits and 18")
		}
		if out.MaxFractionDigits < out.SourceScale {
			return runtime.ColumnFormat{}, fmt.Errorf("max_fraction_digits must be at least source_scale")
		}
	case "number":
		if out.Currency != "" || len(out.Units) > 0 || out.Base != 0 || out.SourceScale != 0 {
			return runtime.ColumnFormat{}, fmt.Errorf("number cannot use currency, units, base, or source_scale")
		}
		if _, ok := runtime.NormalizeColumnFormat(out); !ok {
			return runtime.ColumnFormat{}, fmt.Errorf("invalid number format options")
		}
	case "scaled_number":
		if out.Currency != "" || out.SourceScale != 0 {
			return runtime.ColumnFormat{}, fmt.Errorf("scaled_number cannot use currency or source_scale")
		}
		if out.Base < 2 {
			return runtime.ColumnFormat{}, fmt.Errorf("scaled_number base must be at least 2")
		}
		if len(out.Units) == 0 {
			return runtime.ColumnFormat{}, fmt.Errorf("scaled_number requires at least one unit")
		}
		if _, ok := runtime.NormalizeColumnFormat(out); !ok {
			return runtime.ColumnFormat{}, fmt.Errorf("invalid scaled_number format options")
		}
	default:
		return runtime.ColumnFormat{}, fmt.Errorf("kind must be currency, count, number, or scaled_number")
	}
	return out, nil
}

func validateColumnAlignmentsOverride(columns []string, alignments map[string]string) error {
	known := make(map[string]bool, len(columns))
	for _, column := range columns {
		known[column] = true
	}
	for _, path := range slices.Sorted(maps.Keys(alignments)) {
		align := alignments[path]
		if !known[path] {
			return fmt.Errorf("column alignment %q does not match a default column", path)
		}
		if align != "left" && align != "right" {
			return fmt.Errorf("column alignment %q must be left or right", path)
		}
	}
	return nil
}

func validCurrencyCode(value string) bool {
	if len(value) != 3 {
		return false
	}
	for _, r := range value {
		if r < 'A' || r > 'Z' {
			return false
		}
	}
	return true
}

func validateStreamingOverride(spec runtime.CommandSpec, stream overlay.StreamingOverride) error {
	if spec.Output.Streaming == nil {
		return fmt.Errorf("operation is not declared as streaming")
	}
	if spec.Output.Streaming.Strategy != "sse" && spec.Output.Streaming.Strategy != "ndjson" {
		return fmt.Errorf("unsupported strategy %q", spec.Output.Streaming.Strategy)
	}
	if stream.Data != "json" {
		return fmt.Errorf("data must be json")
	}
	if stream.Collect == nil {
		return fmt.Errorf("collect is required")
	}
	if spec.Output.Streaming.Strategy == "ndjson" && stream.EventNamePath == "" {
		return fmt.Errorf("event_name_path is required for ndjson")
	}
	if stream.Collect.RequireStop && len(stream.Collect.StopEvents)+len(stream.Collect.PauseEvents)+len(stream.Collect.ErrorEvents) == 0 {
		return fmt.Errorf("require_stop needs a terminal event")
	}
	terminal := map[string]string{}
	eventGroups := map[string][]string{"stop": stream.Collect.StopEvents, "pause": stream.Collect.PauseEvents, "error": stream.Collect.ErrorEvents}
	for _, kind := range slices.Sorted(maps.Keys(eventGroups)) {
		events := eventGroups[kind]
		for _, event := range events {
			if event == "" {
				return fmt.Errorf("%s event must not be empty", kind)
			}
			if previous := terminal[event]; previous != "" {
				return fmt.Errorf("event %q is both %s and %s", event, previous, kind)
			}
			terminal[event] = kind
		}
	}
	for i, field := range stream.Collect.Fields {
		if len(field.Events) == 0 || field.To == "" {
			return fmt.Errorf("field %d needs events and to", i)
		}
		if (field.From == "") == (field.Value == "") {
			return fmt.Errorf("field %d needs exactly one of from or value", i)
		}
		switch field.Reduce {
		case "first", "last", "concat", "append":
		default:
			return fmt.Errorf("field %d has unsupported reducer %q", i, field.Reduce)
		}
	}
	if stream.Live != nil && (len(stream.Live.Events) == 0 || stream.Live.From == "") {
		return fmt.Errorf("live needs events and from")
	}
	return nil
}

func validateMutationOverride(override overlay.Override) error {
	switch override.Mutation {
	case "", "read", "write":
		return nil
	default:
		return fmt.Errorf("mutation must be %q or %q, got %q", "read", "write", override.Mutation)
	}
}
