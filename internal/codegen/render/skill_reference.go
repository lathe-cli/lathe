package render

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/lathe-cli/lathe/internal/sourceconfig"
	"github.com/lathe-cli/lathe/pkg/config"
	"github.com/lathe-cli/lathe/pkg/runtime"
)

func renderModuleFiles(manifest *config.Manifest, ref moduleRef, files map[string]skillFile, include SkillInclude) string {
	mod, flat := ref.Module, ref.Module.Flat
	cli := manifest.CLI.Name
	specs := visibleSpecs(mod.Specs)
	var b strings.Builder
	fmt.Fprintf(&b, "# Module `%s`\n\n", referenceCode(moduleName(mod)))
	b.WriteString("## Source\n\n")
	if mod.Source != nil {
		p := SourceProvenance(mod.Source, mod.State)
		fmt.Fprintf(&b, "- Backend: `%s`\n", referenceCode(p.Backend))
		if mod.Source.DefaultHostname != nil {
			fmt.Fprintf(&b, "- Default hostname: `%s`\n", referenceCode(*mod.Source.DefaultHostname))
		}
		fmt.Fprintf(&b, "- Source kind: `%s`\n", referenceCode(p.Kind))
		if p.Kind == "git" {
			fmt.Fprintf(&b, "- Repository: `%s`\n", referenceCode(cmp.Or(p.RepoURL, "unknown")))
			fmt.Fprintf(&b, "- Pinned tag: `%s`\n", valueOrUnknown(referenceCode(p.PinnedTag)))
		}
		for _, line := range sourceInputs(mod.Source) {
			fmt.Fprintf(&b, "- %s\n", line)
		}
		if p.Kind == "git" {
			if p.ResolvedSHA != "" {
				fmt.Fprintf(&b, "- Resolved SHA: `%s`\n", referenceCode(p.ResolvedSHA))
			}
			if p.Reproducible {
				b.WriteString("- Reproducible: yes\n")
			} else {
				b.WriteString("- Reproducible: no\n")
			}
		} else {
			b.WriteString("- Reproducible: no — follows the local working tree; no immutable revision recorded\n")
		}
	}
	b.WriteString("\n")
	shortcutSection := false
	for _, spec := range mod.Specs {
		if spec.Hidden && len(spec.Shortcuts) > 0 {
			if !shortcutSection {
				b.WriteString("## Shortcuts\n\n")
				shortcutSection = true
			}
			for _, shortcut := range spec.Shortcuts {
				fmt.Fprintf(&b, "### `%s %s`\n\n", referenceCode(cli), referenceCode(shortcutPath(moduleName(mod), spec, shortcut, flat)))
				if spec.Short != "" {
					fmt.Fprintf(&b, "- Summary: %s\n", referenceText(spec.Short))
				}
				fmt.Fprintf(&b, "- HTTP: `%s %s`\n", referenceCode(spec.Method), referenceCode(spec.PathTpl))
				fmt.Fprintf(&b, "- Auth: %s\n", authSummary(spec.Security))
				if len(shortcut.Body) == 0 {
					fmt.Fprintf(&b, "- Body: %s\n", bodySummary(spec.RequestBody))
				}
				for _, p := range spec.Params {
					if p.Resolve != nil && !p.Hidden {
						fmt.Fprintf(&b, "- Use `--%s name:<name>` to look up an ID. Preview skips the lookup.\n", referenceCode(p.Flag))
					}
				}
				if preset := shortcutPreset(spec, shortcut); preset != "" {
					fmt.Fprintf(&b, "- Preset: %s\n", preset)
				}
				b.WriteString("\n")
			}
		}
	}
	if len(specs) == 0 {
		b.WriteString("No visible grouped commands. Discover root shortcuts with `commands --json`; use `commands --include-hidden --json` if hidden commands are relevant.\n")
		return b.String()
	}
	groups := groupSpecs(specs)
	groupCount := len(groups)
	descriptions := map[string]string{}
	for _, spec := range specs {
		if spec.GroupShort != "" {
			descriptions[spec.Group] = spec.GroupShort
		}
		for prefix, short := range spec.GroupDescriptions {
			descriptions[prefix] = short
			if _, exists := groups[prefix]; !exists {
				groups[prefix] = nil
			}
		}
	}
	module := moduleName(mod)
	groupNames := slices.SortedFunc(maps.Keys(groups), func(a, b string) int { return slices.Compare(strings.Split(a, "/"), strings.Split(b, "/")) })
	sections := make(map[string]string, len(groups))
	size := b.Len()
	for _, group := range groupNames {
		var b strings.Builder
		fmt.Fprintf(&b, "## %s\n\n", referenceText(group))
		if description := descriptions[group]; description != "" {
			fmt.Fprintf(&b, "- Description: %s\n\n", referenceText(description))
		}
		for _, spec := range groups[group] {
			path := commandPath(cli, module, spec, flat)
			fmt.Fprintf(&b, "### `%s`\n\n", referenceCode(strings.Join(path, " ")))
			if spec.Short != "" {
				fmt.Fprintf(&b, "- Summary: %s\n", referenceText(spec.Short))
			}
			fmt.Fprintf(&b, "- HTTP: `%s %s`\n", referenceCode(spec.Method), referenceCode(spec.PathTpl))
			fmt.Fprintf(&b, "- Auth: %s\n", authSummary(spec.Security))
			fmt.Fprintf(&b, "- Body: %s\n", bodySummary(spec.RequestBody))
			writeShortcuts(&b, cli, mod, spec, flat)
			if len(spec.Params) == 0 {
				b.WriteString("- Flags: none\n")
			} else {
				b.WriteString("- Flags:\n")
				position := 0
				for _, p := range spec.Params {
					if p.Hidden {
						continue
					}
					req := ""
					if p.Required {
						req = ", required"
					}
					def := ""
					if p.Default != "" {
						def = fmt.Sprintf(", default `%s`", referenceCode(p.Default))
					}
					format := ""
					if p.Format != "" {
						format = ", " + referenceText(p.Format)
					}
					enum := ""
					if len(p.Enum) > 0 {
						enum = ", one of: `" + strings.Join(referenceCodeValues(p.Enum), "` | `") + "`"
					}
					if len(p.ItemEnum) > 0 {
						enum = ", items one of: `" + strings.Join(referenceCodeValues(p.ItemEnum), "` | `") + "`"
					}
					contentType := ""
					if notable := notablePartContentType(p); notable != "" {
						contentType = ", part content type `" + strings.ReplaceAll(referenceCode(notable), "`", "'") + "`"
					}
					deprecated := ""
					if p.Deprecated {
						deprecated = ", deprecated"
					}
					if p.Context != "" {
						info := manifest.Contexts[p.Context]
						contextSource := ", context `" + referenceCode(p.Context) + "`"
						if info.Env != "" {
							contextSource += " via `" + referenceCode(info.Env) + "`"
						}
						deprecated += contextSource
					}
					input := fmt.Sprintf("`--%s`", referenceCode(p.Flag))
					if p.Argument != "" {
						position++
						input = fmt.Sprintf("argument %d `[%s]` or `--%s`", position, referenceCode(p.Argument), referenceCode(p.Flag))
					}
					fmt.Fprintf(&b, "  - %s (%s%s%s%s%s%s%s): %s\n", input, referenceText(p.In), req, def, format, enum, contentType, deprecated, referenceText(stripHelpMeta(p.Help)))
				}

			}
			if spec.RequestBody != nil && len(spec.RequestBody.UnsupportedFields) > 0 {
				quoted := make([]string, len(spec.RequestBody.UnsupportedFields))
				for i, name := range spec.RequestBody.UnsupportedFields {
					quoted[i] = "`" + strings.ReplaceAll(referenceCode(name), "`", "'") + "`"
				}
				fmt.Fprintf(&b, "- Unsupported properties: %s cannot be sent by this command.\n", strings.Join(quoted, ", "))
			}
			if out := outputSummary(spec.Output); out != "" {
				fmt.Fprintf(&b, "- Output: %s\n", out)
			}
			writeOperationContext(&b, spec)
			writeExamples(&b, spec)
			b.WriteString("\n")
		}
		sections[group] = b.String()
		size += b.Len()
	}
	if len(specs) <= 100 && groupCount <= 20 && size-1 <= 64*1024 {
		for _, group := range groupNames {
			b.WriteString(sections[group])
		}
	} else {
		b.WriteString("## Command groups\n\n")
		used := map[string]bool{}
		for _, group := range groupNames {
			count := len(groups[group])
			if count == 0 {
				fmt.Fprintf(&b, "- `%s`: %s\n", referenceCode(group), referenceText(descriptions[group]))
				continue
			}
			groupPath := ref.writeGroup(files, used, group, sections[group])
			if include.Files["references/modules/"+groupPath] != SkillFileOmit {
				label := "commands"
				if count == 1 {
					label = "command"
				}
				fmt.Fprintf(&b, "- [`%s`](%s) (%d %s)\n", referenceCode(group), groupPath, count, label)
			}
		}
	}
	return strings.TrimRight(b.String(), "\n") + "\n"
}

func shortcutPath(module string, spec runtime.CommandSpec, shortcut runtime.CommandShortcut, flat bool) string {
	if shortcut.Scope != "group" {
		return shortcut.Use
	}
	spec.Use = shortcut.Use
	return strings.Join(commandPath("", module, spec, flat)[1:], " ")
}

func writeShortcuts(b *strings.Builder, cli string, mod SkillModule, spec runtime.CommandSpec, flat bool) {
	if len(spec.Shortcuts) == 0 {
		return
	}
	b.WriteString("- Shortcuts:\n")
	for _, shortcut := range spec.Shortcuts {
		preset := shortcutPreset(spec, shortcut)
		if preset == "" {
			fmt.Fprintf(b, "  - `%s %s`\n", referenceCode(cli), referenceCode(shortcutPath(moduleName(mod), spec, shortcut, flat)))
			continue
		}
		fmt.Fprintf(b, "  - `%s %s` preset %s\n", referenceCode(cli), referenceCode(shortcutPath(moduleName(mod), spec, shortcut, flat)), preset)
	}
}

func shortcutPreset(spec runtime.CommandSpec, shortcut runtime.CommandShortcut) string {
	keys := slices.Sorted(maps.Keys(shortcut.Params))
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		flag := ""
		if index, count := paramByNameOrFlag(spec.Params, key); count == 1 {
			if spec.Params[index].Hidden {
				continue
			}
			flag = spec.Params[index].Flag
		}
		if flag == "" {
			flag = key
		}
		parts = append(parts, fmt.Sprintf("`--%s=%s`", referenceCode(flag), referenceCode(shortcut.Params[key])))
	}
	if len(shortcut.Body) > 0 {
		parts = append(parts, fmt.Sprintf("fixed body fields `%s`", referenceCode(string(shortcut.Body))))
	}
	return strings.Join(parts, ", ")
}

func writeOperationContext(b *strings.Builder, spec runtime.CommandSpec) {
	writeStringList(b, "Notes", spec.Notes)
	writeStringList(b, "Prerequisites", spec.Prerequisites)
	if len(spec.SearchTerms) > 0 {
		terms := make([]string, 0, len(spec.SearchTerms))
		for _, term := range spec.SearchTerms {
			terms = append(terms, "`"+strings.ReplaceAll(referenceCode(term), "`", "'")+"`")
		}
		fmt.Fprintf(b, "- Search terms: %s\n", strings.Join(terms, ", "))
	}
	if spec.SetContext != nil {
		param := spec.SetContext.Param
		if index, count := paramByNameOrFlag(spec.Params, param); count == 1 {
			param = spec.Params[index].Flag
		}
		fmt.Fprintf(b, "- Sets context `%s` from parameter `%s` after success.\n", referenceCode(spec.SetContext.Name), strings.ReplaceAll(referenceCode(param), "`", "'"))
	}
	if len(spec.KnownErrors) == 0 {
		return
	}
	b.WriteString("- Known errors:\n")
	for _, err := range spec.KnownErrors {
		label := "unspecified status"
		if err.Status != 0 {
			label = fmt.Sprintf("HTTP %d", err.Status)
		}
		cause := referenceText(err.Cause)
		if cause == "" {
			fmt.Fprintf(b, "  - %s\n", label)
			continue
		}
		fmt.Fprintf(b, "  - %s: %s\n", label, cause)
	}
}

func writeStringList(b *strings.Builder, label string, values []string) {
	if len(values) == 0 {
		return
	}
	fmt.Fprintf(b, "- %s:\n", label)
	for _, value := range values {
		fmt.Fprintf(b, "  - %s\n", referenceText(value))
	}
}

func writeExample(b *strings.Builder, example string) {
	text := strings.TrimRight(example, "\n")
	if strings.Contains(text, "\n") {
		fence := markdownFence(text)
		fmt.Fprintf(b, "- Example:\n\n%s\n%s\n%s\n", fence, text, fence)
		return
	}
	fmt.Fprintf(b, "- Example: `%s`\n", referenceCode(text))
}

func writeExamples(b *strings.Builder, spec runtime.CommandSpec) {
	examples := spec.Examples
	if len(examples) == 0 && spec.Example != "" {
		examples = []runtime.CommandExample{{Command: spec.Example}}
	}
	if len(examples) == 0 {
		return
	}
	if len(examples) == 1 {
		example := examples[0]
		if example.Summary == "" && example.Command != "" && len(example.BodyShape) == 0 && example.OutputHints == nil && len(example.FollowUpCommands) == 0 {
			writeExample(b, example.Command)
			return
		}
	}
	b.WriteString("- Examples:\n")
	for _, example := range examples {
		summary := referenceText(example.Summary)
		if summary == "" {
			summary = "Example"
		}
		fmt.Fprintf(b, "  - %s\n", summary)
		if example.Command != "" {
			fmt.Fprintf(b, "    Command: `%s`\n", referenceCode(example.Command))
		}
		if len(example.BodyShape) > 0 {
			fmt.Fprintf(b, "    Body shape: `%s`\n", referenceCode(string(example.BodyShape)))
		}
		if example.OutputHints != nil {
			if example.OutputHints.IDPath != "" {
				fmt.Fprintf(b, "    Output ID path: `%s`\n", referenceCode(example.OutputHints.IDPath))
			}
			if example.OutputHints.ListPath != "" {
				fmt.Fprintf(b, "    Output list path: `%s`\n", referenceCode(example.OutputHints.ListPath))
			}
		}
		if len(example.FollowUpCommands) > 0 {
			b.WriteString("    Follow-up commands:\n")
			for _, command := range example.FollowUpCommands {
				fmt.Fprintf(b, "      - `%s`\n", referenceCode(command))
			}
		}
	}
}

func markdownFence(text string) string {
	fence := "```"
	for strings.Contains(text, fence) {
		fence += "`"
	}
	return fence
}

func visibleSpecs(specs []runtime.CommandSpec) []runtime.CommandSpec {
	out := make([]runtime.CommandSpec, 0, len(specs))
	for _, spec := range specs {
		if !spec.Hidden {
			out = append(out, spec)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Group == out[j].Group {
			return out[i].Use < out[j].Use
		}
		return out[i].Group < out[j].Group
	})
	return out
}

func groupSpecs(specs []runtime.CommandSpec) map[string][]runtime.CommandSpec {
	out := map[string][]runtime.CommandSpec{}
	for _, spec := range specs {
		group := spec.Group
		if group == "" {
			group = "Commands"
		}
		out[group] = append(out[group], spec)
	}
	return out
}

func moduleName(mod SkillModule) string {
	if mod.Source != nil && mod.Source.DisplayName != "" {
		return mod.Source.DisplayName
	}
	if mod.Source != nil && mod.Source.Name != "" {
		return mod.Source.Name
	}
	if mod.State != nil && mod.State.Source != "" {
		return mod.State.Source
	}
	return "module"
}

func sourceInputs(src *sourceconfig.Source) []string {
	switch src.Backend {
	case sourceconfig.BackendSwagger:
		return []string{"Files: `" + strings.Join(referenceCodeValues(src.Swagger.Files), "`, `") + "`"}
	case sourceconfig.BackendOpenAPI3:
		return []string{"Files: `" + strings.Join(referenceCodeValues(src.OpenAPI3.Files), "`, `") + "`"}
	case sourceconfig.BackendProto:
		lines := []string{"Entries: `" + strings.Join(referenceCodeValues(src.Proto.Entries), "`, `") + "`"}
		if len(src.Proto.ImportRoots) > 0 {
			lines = append(lines, "Import roots: `"+strings.Join(referenceCodeValues(src.Proto.ImportRoots), "`, `")+"`")
		}
		if len(src.Proto.Staging) > 0 {
			lines = append(lines, fmt.Sprintf("Staging entries: `%d`", len(src.Proto.Staging)))
		}
		return lines
	case sourceconfig.BackendGraphQL:
		if src.GraphQL == nil {
			return nil
		}
		lines := []string{"Schema: `" + referenceCode(src.GraphQL.Schema) + "`"}
		if src.GraphQL.Expose != nil {
			if len(src.GraphQL.Expose.Queries) > 0 {
				lines = append(lines, "Expose queries: `"+strings.Join(referenceCodeValues(src.GraphQL.Expose.Queries), "`, `")+"`")
			}
			if len(src.GraphQL.Expose.Mutations) > 0 {
				lines = append(lines, "Expose mutations: `"+strings.Join(referenceCodeValues(src.GraphQL.Expose.Mutations), "`, `")+"`")
			}
		}
		if len(src.GraphQL.Groups) > 0 {
			lines = append(lines, fmt.Sprintf("Group policies: `%d`", len(src.GraphQL.Groups)))
		}
		if len(src.GraphQL.Output) > 0 {
			lines = append(lines, fmt.Sprintf("Output policies: `%d`", len(src.GraphQL.Output)))
		}
		if src.GraphQL.Selection != nil {
			parts := make([]string, 0, 2)
			if src.GraphQL.Selection.MaxDepth != nil {
				parts = append(parts, fmt.Sprintf("max depth `%d`", *src.GraphQL.Selection.MaxDepth))
			}
			if len(src.GraphQL.Selection.Prune) > 0 {
				parts = append(parts, fmt.Sprintf("prune rules `%d`", len(src.GraphQL.Selection.Prune)))
			}
			if len(parts) > 0 {
				lines = append(lines, "Selection policy: "+strings.Join(parts, "; "))
			}
		}
		return lines
	default:
		return nil
	}
}

func commandPath(cli, module string, spec runtime.CommandSpec, flat bool) []string {
	path := []string{cli}
	if !flat {
		path = append(path, module)
	}
	path = append(path, spec.GroupSegments()...)
	return append(path, spec.Use)
}

func legacyCommandPath(cli, module string, spec runtime.CommandSpec, flat bool) []string {
	path := []string{cli}
	if !flat {
		path = append(path, module)
	}
	if spec.Group != "" {
		path = append(path, strings.ToLower(spec.Group))
	}
	return append(path, spec.Use)
}

func authSummary(security *runtime.SecurityHint) string {
	summary := "required"
	if security != nil && security.Public {
		summary = "public"
	} else if security != nil && len(security.Scopes) > 0 {
		scopes := make([]string, len(security.Scopes))
		for i, scope := range security.Scopes {
			scopes[i] = "`" + strings.ReplaceAll(referenceCode(scope), "`", "'") + "`"
		}
		summary = "required; scopes: " + strings.Join(scopes, ", ")
	}
	if security == nil || len(security.Requirements) == 0 {
		return summary
	}
	return summary + "; accepts: " + securityAccepts(security)
}

func securityAccepts(security *runtime.SecurityHint) string {
	alts := make([]string, len(security.Requirements))
	for i, req := range security.Requirements {
		if len(req.Schemes) == 0 {
			alts[i] = "`anonymous`"
			continue
		}
		parts := make([]string, len(req.Schemes))
		for j, scheme := range req.Schemes {
			parts[j] = "`" + strings.ReplaceAll(referenceCode(scheme.String()), "`", "'") + "`"
		}
		alts[i] = strings.Join(parts, " + ")
	}
	return strings.Join(alts, " | ")
}

func notablePartContentType(param runtime.ParamSpec) string {
	if param.In != runtime.InFormData {
		return ""
	}
	switch param.ContentType {
	case "", "text/plain", "application/octet-stream", "application/json":
		return ""
	default:
		return param.ContentType
	}
}

func bodySummary(body *runtime.RequestBody) string {
	if body == nil {
		return "none"
	}
	state := "optional"
	if body.Required {
		state = "required"
	}
	if body.Template != "" {
		merge := body.MergePath
		if merge == "" {
			merge = "the document root"
		}
		return state + "; templated body, set inputs under `" + referenceCode(merge) + "` with --set/--set-str/--file"
	}
	if body.MediaType != "" {
		state += "; media type `" + referenceCode(body.MediaType) + "`"
	}
	if body.RuntimeSchema != nil {
		state += "; runtime schema preflight"
	}
	return state
}

func outputSummary(out runtime.OutputHints) string {
	parts := make([]string, 0, 6)
	if out.ListPath != "" {
		parts = append(parts, "list path `"+referenceCode(out.ListPath)+"`")
	}
	if len(out.DefaultColumns) > 0 {
		parts = append(parts, "columns `"+strings.Join(referenceCodeValues(out.DefaultColumns), "`, `")+"`")
	}
	for _, path := range out.DefaultColumns {
		if out.ColumnFormats[path].Kind == "count" {
			parts = append(parts, "table array count `"+referenceCode(path)+"` (empty array: 0; missing, null, or non-array: blank)")
		}
	}
	if out.ResponseMediaType != "" {
		parts = append(parts, "response media `"+referenceCode(out.ResponseMediaType)+"`")
	}
	if out.Pagination != nil {
		parts = append(parts, "pagination `"+referenceCode(out.Pagination.Strategy)+"`")
	}
	if out.Streaming != nil {
		streaming := "streaming `" + referenceCode(out.Streaming.Strategy) + "`"
		if out.Streaming.Policy != nil {
			streaming += ", collected"
			if out.Streaming.Policy.Live != nil {
				streaming += ", live `--stream`"
			}
		}
		parts = append(parts, streaming)
	}
	if out.Binary {
		parts = append(parts, "binary response: write with --output-file <new-path> or - for stdout (exact flag in output.binary.flag)")
	}
	return strings.Join(parts, "; ")
}

func oneLine(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, strings.Join(strings.Fields(s), " "))
}

func referenceText(s string) string {
	return strings.NewReplacer("`", "'", "|", "&#124;", "#", "&#35;", "<", "&lt;").Replace(oneLine(s))
}

func referenceCode(s string) string {
	return strings.ReplaceAll(oneLine(s), "`", "'")
}

func referenceCodeValues(values []string) []string {
	out := make([]string, len(values))
	for i, value := range values {
		out[i] = referenceCode(value)
	}
	return out
}

func stripHelpMeta(s string) string {
	if i := strings.LastIndex(s, " ("); i >= 0 && strings.HasSuffix(s, ")") {
		return s[:i]
	}
	return s
}

func valueOrUnknown(s string) string {
	if s == "" {
		return "`unknown`"
	}
	return s
}
