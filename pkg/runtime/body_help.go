package runtime

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/lathe-cli/lathe/internal/mediatype"
	"github.com/spf13/cobra"
)

func attachBodyHelp(cmd, root *cobra.Command, spec CommandSpec, flags CatalogBodyFlags) {
	body := spec.RequestBody
	if body == nil || !mediatype.SupportsJSONBody(body.MediaType) || body.Schema == nil {
		return
	}
	resolved := resolveSchema(body.Schema, body.Defs)
	if resolved == nil {
		return
	}
	isArrayRoot := resolved.Type == "array" && resolved.Items != nil
	if len(resolved.Properties) == 0 && !isArrayRoot {
		return
	}
	cmd.SetHelpFunc(func(c *cobra.Command, args []string) {
		original := c.Long
		defer func() { c.Long = original }()
		if summary := bodyHelpSummaryForCmd(c, spec, flags); summary != "" {
			if c.Long == "" {
				c.Long = c.Short
			}
			c.Long = strings.TrimSpace(c.Long + "\n\n" + summary)
		}
		parent := cmd.Parent()
		if parent == nil {
			parent = root
		}
		parent.HelpFunc()(c, args)
	})
}

func bodyHelpSummaryForCmd(cmd *cobra.Command, spec CommandSpec, flags CatalogBodyFlags) string {
	body := spec.RequestBody
	if body == nil || body.Schema == nil {
		return ""
	}
	var fixed map[string]json.RawMessage
	if len(body.Preset) > 0 {
		if err := json.Unmarshal(body.Preset, &fixed); err != nil {
			return ""
		}
	}
	params := map[string]ParamSpec{}
	for _, p := range spec.Params {
		if p.In == InBody || p.In == InVariable {
			params[p.Name] = p
		}
	}
	rootSchema := resolveSchema(body.Schema, body.Defs)
	if rootSchema == nil {
		return ""
	}
	const limit = 12
	var lines []string
	var firstTruncated string
	var visit func(*SchemaSpec, string, int, map[string]bool)
	visit = func(schema *SchemaSpec, prefix string, depth int, onPath map[string]bool) {
		if schema == nil {
			return
		}
		if schema.Ref != "" {
			if name := SchemaDefName(schema.Ref); name != "" {
				if onPath[name] {
					if firstTruncated == "" && prefix != "" {
						firstTruncated = prefix
					}
					return
				}
				onPath = cloneSeenMap(onPath)
				onPath[name] = true
			}
		}
		schema = resolveSchema(schema, body.Defs)
		if schema == nil {
			return
		}
		names := slices.Sorted(maps.Keys(schema.Properties))
		for _, required := range []bool{true, false} {
			for _, name := range names {
				if len(lines) > limit {
					return
				}
				rawField := schema.Properties[name]
				if rawField == nil || (prefix == "" && fixed[name] != nil) || slices.Contains(schema.Required, name) != required {
					continue
				}
				path := joinBodyPath(prefix, name)
				p := params[path]
				if p.In == InBody && p.NestedBody != (prefix != "") {
					p = ParamSpec{}
				}
				if p.Hidden || name == "" || strings.IndexFunc(name, unicode.IsControl) >= 0 {
					continue
				}
				field := resolveSchema(rawField, body.Defs)
				if field == nil {
					field = rawField
				}
				kind := bodyHelpSchemaKind(field, body.Defs)
				target := path
				expandTarget := rawField
				if itemSchema, isArr := resolveArraySchema(rawField, body.Defs); isArr {
					expandTarget = itemSchema
					field = resolveSchema(itemSchema, body.Defs)
					if field == nil {
						field = itemSchema
					}
					target += "[0]"
					itemKind := bodyHelpSchemaKind(field, body.Defs)
					if itemKind != "" {
						kind = itemKind + "[]"
					}
				}
				if required {
					kind += ", required"
					if prefix != "" {
						kind += " in " + prefix
					}
				}
				setter, options := bodyFieldHelp(body.Schema, body.Defs, flags, p, field, name, target)
				kind += options
				lines = append(lines, fmt.Sprintf("  %s (%s)  %s", path, kind, setter))
				resolvedExpand := resolveSchema(expandTarget, body.Defs)
				hasChildren := resolvedExpand != nil && len(resolvedExpand.Properties) > 0
				if hasChildren && !strings.ContainsAny(name, ".[]= ") {
					if depth < 3 {
						visit(expandTarget, target, depth+1, onPath)
					} else if firstTruncated == "" {
						firstTruncated = path
					}
				}
			}
		}
	}

	isArrayRoot := false
	if itemSchema, isArr := resolveArraySchema(body.Schema, body.Defs); isArr {
		isArrayRoot = true
		visit(itemSchema, "[0]", 1, map[string]bool{})
	} else {
		visit(body.Schema, "", 1, map[string]bool{})
	}
	if len(lines) == 0 {
		return ""
	}
	truncated := len(lines) > limit
	if truncated {
		lines = lines[:limit]
		lines = append(lines, "  …")
	}
	state := "optional"
	switch {
	case body.EmptyObject:
		state = "optional, defaults to {}"
	case body.Template != "":
		if len(rootSchema.Required) > 0 {
			state = "required"
		}
	case body.Required:
		state = "required"
	}
	if isArrayRoot {
		state += ", array"
	}
	if firstTruncated != "" && cmd != nil && cmd.Root() != nil && findChildCommand(cmd.Root(), "commands") != nil {
		cmdPath := commandTokens(cmd)
		if len(cmdPath) > 0 {
			lines = append(lines, fmt.Sprintf("  Inspect nested fields: %s commands show %s --body-path %s", cmd.Root().Name(), strings.Join(cmdPath, " "), firstTruncated))
		}
	}
	return "Request body (" + state + ")\n" + strings.Join(lines, "\n")
}

func commandTokens(cmd *cobra.Command) []string {
	var tokens []string
	for cur := cmd; cur != nil && cur.Parent() != nil; cur = cur.Parent() {
		tokens = append(tokens, cur.Name())
	}
	slices.Reverse(tokens)
	return tokens
}

func bodyHelpSchemaKind(field *SchemaSpec, defs map[string]*SchemaSpec) string {
	field = resolveSchema(field, defs)
	if field == nil {
		return "JSON"
	}
	if field.Type != "" {
		return field.Type
	}
	if len(field.Properties) > 0 {
		return "object"
	}
	if len(field.AnyOf) == 2 {
		types := make([]string, 0, 2)
		for _, branch := range field.AnyOf {
			b := resolveSchema(branch, defs)
			if b != nil && b.Type != "" {
				types = append(types, b.Type)
			}
		}
		if slices.Contains(types, "string") && slices.Contains(types, "integer") {
			return "string"
		}
	}
	return "JSON"
}

func bodyFieldHelp(schema *SchemaSpec, defs map[string]*SchemaSpec, flags CatalogBodyFlags, p ParamSpec, field *SchemaSpec, name, target string) (string, string) {
	setter := "--" + flags.File + " <path>"
	segments, err := parsePath(target)
	if err != nil || sensitiveSchemaPathWithDefs(schema, defs, segments) || isSensitiveStringParam(p) || strings.ContainsAny(name, ".[]= ") {
		return setter, ""
	}
	if p.Flag != "" {
		setter = "--" + p.Flag
	} else {
		setter = bodyFieldSetter(flags, target, bodyHelpSchemaKind(field, defs))
	}
	if field == nil || len(field.Enum) == 0 {
		return setter, ""
	}
	var values []string
	for _, v := range field.Enum {
		if len(values) == 6 {
			values = append(values, "…")
			break
		}
		values = append(values, strconv.Quote(v))
	}
	return setter, ", one of " + strings.Join(values, ", ")
}

func bodyFieldSetter(flags CatalogBodyFlags, target, kind string) string {
	assignment := "'" + strings.ReplaceAll(target, "'", "'\\''") + "=<value>'"
	switch kind {
	case "string":
		return "--" + flags.SetStr + " " + assignment
	case "integer", "number", "boolean":
		return "--" + flags.Set + " " + assignment
	}
	return "--" + flags.File + " <path>"
}
