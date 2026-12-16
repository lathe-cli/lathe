package render

import (
	"path"
	"strings"

	"github.com/lathe-cli/lathe/internal/codegen/normalize"
	"github.com/lathe-cli/lathe/internal/overlay"
	"github.com/lathe-cli/lathe/pkg/runtime"
)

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

func effectiveCommandDefaults(spec runtime.CommandSpec, defaults overlay.Defaults, legacyUse string) (overlay.Override, int) {
	var out overlay.Override
	flagsRuleIdx := -1
	for rIdx, rule := range defaults.Commands {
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
				flagsRuleIdx = rIdx
			}
			if rule.Body.EmptyObject != nil {
				v := *rule.Body.EmptyObject
				out.Body.EmptyObject = &v
			}
		}
	}
	return out, flagsRuleIdx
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
	if !explicit && len(override.Body.Flags.Paths) > 0 {
		params, setOnly, err := normalize.ExpandJSONBodyFlagsSubset(*spec, override.Body.Flags.Paths)
		if err != nil {
			return err
		}
		if len(params) == 0 {
			return nil
		}
		spec.Params = append(spec.Params, params...)
		spec.RequestBody.SetOnlyFields = setOnly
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
