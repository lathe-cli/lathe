package render

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/lathe-cli/lathe/internal/commandname"
	"github.com/lathe-cli/lathe/internal/overlay"
	"github.com/lathe-cli/lathe/pkg/runtime"
)

func RemapGroups(specs []runtime.CommandSpec, mapping map[string]string, overrides map[string]overlay.GroupOverride) ([]runtime.CommandSpec, error) {
	if len(mapping) == 0 {
		return specs, nil
	}
	known := map[string]bool{}
	for _, spec := range specs {
		known[spec.Group] = true
	}
	for _, group := range slices.Sorted(maps.Keys(mapping)) {
		if !known[group] {
			return nil, fmt.Errorf("openapi3.tag_groups entry %q matched no exposed command groups", group)
		}
	}
	mapped := make([]runtime.CommandSpec, len(specs))
	descriptions := map[string]string{}
	paths := map[string]string{}
	for i, spec := range specs {
		next := spec
		if target, ok := mapping[spec.Group]; ok {
			if err := runtime.ValidateGroupPath(target); err != nil {
				return nil, err
			}
			next.Group = target
			next.GroupPath = strings.Split(strings.ToLower(target), "/")
		}
		key := strings.Join(next.GroupSegments(), " ") + " " + commandname.UseName(next.Use)
		if original, ok := paths[key]; ok && original != spec.Group {
			return nil, fmt.Errorf("openapi3.tag_groups creates command path conflict %q between groups %q and %q", key, original, spec.Group)
		}
		paths[key] = spec.Group
		if override, ok := overrides[next.Group]; ok {
			descriptions[next.Group] = override.Short
		} else if previous := descriptions[next.Group]; previous != "" && spec.GroupShort != "" && previous != spec.GroupShort {
			return nil, fmt.Errorf("openapi3.tag_groups merges conflicting descriptions for group %q: set overlay groups.%s.short", next.Group, next.Group)
		} else if spec.GroupShort != "" {
			descriptions[next.Group] = spec.GroupShort
		}
		mapped[i] = next
	}
	for i := range mapped {
		mapped[i].GroupShort = descriptions[mapped[i].Group]
	}
	return mapped, nil
}
