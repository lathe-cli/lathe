package app

import (
	"fmt"
	"maps"
	"mime"
	"slices"

	"github.com/lathe-cli/lathe/internal/codegen/render"
	"github.com/lathe-cli/lathe/pkg/config"
	"github.com/lathe-cli/lathe/pkg/runtime"
)

type App struct {
	Manifest  *config.Manifest
	Modules   []Module
	Workflows []runtime.WorkflowSpec
	Skill     *Skill
}

type Module struct {
	Source     string
	CLIName    string
	Flat       bool
	Specs      []runtime.CommandSpec
	Provenance runtime.SourceProvenance
}

type Skill struct {
	Dir     string
	Include render.SkillInclude
	Modules []render.SkillModule
	Bundle  bool
}

func (a *App) Validate() error {
	names := make([]string, 0, len(a.Modules))
	for _, m := range a.Modules {
		if m.Flat {
			continue
		}
		names = append(names, m.CLIName)
	}
	for _, workflow := range a.Workflows {
		names = append(names, workflow.Use)
		names = append(names, workflow.Aliases...)
	}
	if err := render.ValidateModuleNames(names); err != nil {
		return err
	}
	var groupReserved []string
	for _, workflow := range a.Workflows {
		groupReserved = append(groupReserved, workflow.Use)
		groupReserved = append(groupReserved, workflow.Aliases...)
	}
	for _, module := range a.Modules {
		for _, spec := range module.Specs {
			for _, shortcut := range spec.Shortcuts {
				if shortcut.Scope == "" {
					groupReserved = append(groupReserved, shortcut.Use)
				}
			}
		}
	}
	for _, module := range a.Modules {
		nested := false
		for _, spec := range module.Specs {
			nested = nested || len(spec.GroupSegments()) > 1 || len(spec.Shortcuts) > 0
		}
		if nested {
			if err := runtime.ValidateCommandGroups(module.Specs, groupReserved); err != nil {
				return err
			}
		}
		for _, spec := range module.Specs {
			if err := validateCommandContexts(a.Manifest, spec); err != nil {
				return fmt.Errorf("command %q: %w", spec.Use, err)
			}
			if err := validateMultipartBody(spec); err != nil {
				return fmt.Errorf("command %q: %w", spec.Use, err)
			}
		}
	}
	for _, workflow := range a.Workflows {
		for _, step := range workflow.Steps {
			if err := validateCommandContexts(a.Manifest, step.Operation); err != nil {
				return fmt.Errorf("workflow %q step %q: %w", workflow.Use, step.ID, err)
			}
		}
	}
	if a.Skill != nil {
		if err := render.ValidateSkillDirectoryWithInclude(a.Skill.Dir, a.Manifest, a.Skill.Modules, a.Skill.Include); err != nil {
			return err
		}
	}
	return nil
}

func validateCommandContexts(manifest *config.Manifest, spec runtime.CommandSpec) error {
	contexts := map[string]config.ContextInfo(nil)
	if manifest != nil {
		contexts = manifest.Contexts
	}
	for _, param := range spec.Params {
		if param.Context == "" {
			continue
		}
		if _, ok := contexts[param.Context]; !ok {
			return fmt.Errorf("parameter %q references unknown context %q", param.Name, param.Context)
		}
		if param.GoType != "string" {
			return fmt.Errorf("context parameter %q must be a string", param.Name)
		}
	}
	if spec.SetContext == nil {
		return nil
	}
	if _, ok := contexts[spec.SetContext.Name]; !ok {
		return fmt.Errorf("sets unknown context %q", spec.SetContext.Name)
	}
	matches := 0
	for _, kind := range []string{"key", "flag", "name"} {
		for _, param := range spec.Params {
			value := param.Name
			switch kind {
			case "key":
				value = param.Key()
			case "flag":
				value = param.Flag
			}
			if value == spec.SetContext.Param {
				matches++
				if param.GoType != "string" {
					return fmt.Errorf("context source parameter %q must be a string", spec.SetContext.Param)
				}
			}
		}
		if matches != 0 {
			break
		}
	}
	if matches != 1 {
		return fmt.Errorf("context source parameter %q must match exactly one operation parameter", spec.SetContext.Param)
	}
	return nil
}

func validateMultipartBody(spec runtime.CommandSpec) error {
	if spec.RequestBody == nil || !multipartMediaType(spec.RequestBody.MediaType) {
		return nil
	}
	unsupported := make(map[string]bool, len(spec.RequestBody.UnsupportedFields))
	for _, name := range spec.RequestBody.UnsupportedFields {
		unsupported[name] = true
	}
	var blocked []string
	for _, name := range multipartRequiredNames(spec.RequestBody.Schema, spec.RequestBody.Defs) {
		if unsupported[name] {
			blocked = append(blocked, name)
		}
	}
	if len(blocked) > 0 {
		return fmt.Errorf("required multipart field %q has no supported part encoding; ignore the command in an overlay or change the spec", blocked[0])
	}
	if multipartHasFormData(spec.Params) {
		return nil
	}
	if len(spec.RequestBody.UnsupportedFields) > 0 || multipartObjectSchema(spec.RequestBody.Schema, spec.RequestBody.Defs) {
		if spec.RequestBody.Required {
			return fmt.Errorf("required multipart body has no supported part encoding; ignore the command in an overlay or change the spec")
		}
		return nil
	}
	return fmt.Errorf("multipart body has no supported part encoding; ignore the command in an overlay or change the spec")
}

func multipartRequiredNames(schema *runtime.SchemaSpec, defs map[string]*runtime.SchemaSpec) []string {
	seen := map[string]bool{}
	visited := map[string]bool{}
	var walk func(*runtime.SchemaSpec)
	walk = func(s *runtime.SchemaSpec) {
		if s == nil {
			return
		}
		if ref := runtime.SchemaDefName(s.Ref); ref != "" {
			if visited[ref] {
				return
			}
			visited[ref] = true
			defer delete(visited, ref)
		}
		resolved := runtime.ResolveSchema(s, defs)
		if resolved == nil {
			return
		}
		for _, name := range resolved.Required {
			seen[name] = true
		}
		for _, child := range resolved.AllOf {
			walk(child)
		}
	}
	walk(schema)
	return slices.Sorted(maps.Keys(seen))
}

func multipartObjectSchema(schema *runtime.SchemaSpec, defs map[string]*runtime.SchemaSpec) bool {
	return multipartObjectSchemaWalk(schema, defs, map[string]bool{})
}

func multipartObjectSchemaWalk(schema *runtime.SchemaSpec, defs map[string]*runtime.SchemaSpec, visited map[string]bool) bool {
	if schema == nil {
		return false
	}
	if ref := runtime.SchemaDefName(schema.Ref); ref != "" {
		if visited[ref] {
			return true
		}
		visited[ref] = true
		defer delete(visited, ref)
	}
	resolved := runtime.ResolveSchema(schema, defs)
	if resolved == nil || len(resolved.OneOf) > 0 || len(resolved.AnyOf) > 0 || (resolved.Type != "" && resolved.Type != "object") {
		return false
	}
	if len(resolved.AllOf) == 0 {
		return resolved.Type == "object" || len(resolved.Properties) > 0 || resolved.AdditionalProperties != nil
	}
	for _, child := range resolved.AllOf {
		if !multipartObjectSchemaWalk(child, defs, visited) {
			return false
		}
	}
	return true
}

func multipartHasFormData(params []runtime.ParamSpec) bool {
	for _, param := range params {
		if param.In == runtime.InFormData {
			return true
		}
	}
	return false
}

func multipartMediaType(mediaType string) bool {
	parsed, _, err := mime.ParseMediaType(mediaType)
	return err == nil && parsed == "multipart/form-data"
}

func (a *App) Write() error {
	if err := a.Validate(); err != nil {
		return err
	}
	var output render.Output
	mounts := make([]render.ModuleMount, 0, len(a.Modules))
	sources := make([]runtime.SourceProvenance, 0, len(a.Modules))
	for _, m := range a.Modules {
		if err := output.Module(m.Source, m.CLIName, m.Specs); err != nil {
			return err
		}
		mounts = append(mounts, render.ModuleMount{Name: m.Source, Flat: m.Flat})
		sources = append(sources, m.Provenance)
	}
	opts := render.ModulesGenOptions{Sources: sources}
	if a.Skill != nil && a.Skill.Bundle {
		opts.SkillBundle = &render.SkillBundleMount{Root: render.SkillDirName(a.Manifest.CLI.Name)}
	}
	opts.Workflows = len(a.Workflows) > 0
	if err := output.Workflows(a.Workflows); err != nil {
		return err
	}
	if err := output.ModulesGen(mounts, opts); err != nil {
		return err
	}
	if a.Skill == nil {
		if err := output.Skill("", nil, nil, render.SkillInclude{}, false); err != nil {
			return err
		}
	} else if err := output.Skill(a.Skill.Dir, a.Manifest, a.Skill.Modules, a.Skill.Include, a.Skill.Bundle); err != nil {
		return err
	}
	return output.Write()
}
