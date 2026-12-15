package runtime

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/spf13/cobra"
)

func attachBodyHelp(cmd, root *cobra.Command, spec CommandSpec, flags CatalogBodyFlags) {
	body := spec.RequestBody
	if body.Template != "" || !supportsJSONBodyBuilder(body.MediaType) || body.Schema == nil || len(body.Schema.Properties) == 0 {
		return
	}
	cmd.SetHelpFunc(func(c *cobra.Command, args []string) {
		original := c.Long
		defer func() { c.Long = original }()
		if summary := bodyHelpSummary(spec, flags); summary != "" {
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

func bodyHelpSummary(spec CommandSpec, flags CatalogBodyFlags) string {
	body := spec.RequestBody
	var fixed map[string]json.RawMessage
	if len(body.Preset) > 0 {
		if err := json.Unmarshal(body.Preset, &fixed); err != nil {
			return ""
		}
	}
	params := map[string]ParamSpec{}
	for _, p := range spec.Params {
		if p.In == InBody {
			params[p.Name] = p
		}
	}
	const limit = 12
	var lines []string
	var visit func(*SchemaSpec, string, int)
	visit = func(schema *SchemaSpec, prefix string, depth int) {
		names := slices.Sorted(maps.Keys(schema.Properties))
		for _, required := range []bool{true, false} {
			for _, name := range names {
				if len(lines) > limit {
					return
				}
				field := schema.Properties[name]
				if field == nil || (prefix == "" && fixed[name] != nil) || slices.Contains(schema.Required, name) != required {
					continue
				}
				path := joinBodyPath(prefix, name)
				p := params[path]
				if p.NestedBody != (prefix != "") {
					p = ParamSpec{}
				}
				if p.Hidden || name == "" || strings.IndexFunc(name, unicode.IsControl) >= 0 {
					continue
				}
				kind := field.Type
				if kind == "" {
					kind = "JSON"
				}
				target := path
				if kind == "array" && field.Items != nil {
					field = field.Items
					target += "[0]"
					if field.Type != "" {
						kind = field.Type + "[]"
					}
				}
				if required {
					kind += ", required"
					if prefix != "" {
						kind += " in " + prefix
					}
				}
				setter, options := bodyFieldHelp(body.Schema, flags, p, field, name, target)
				kind += options
				lines = append(lines, fmt.Sprintf("  %s (%s)  %s", path, kind, setter))
				if depth < 2 && len(field.Properties) > 0 && !strings.ContainsAny(name, ".[]= ") {
					visit(field, target, depth+1)
				}
			}
		}
	}
	visit(body.Schema, "", 1)
	if len(lines) == 0 {
		return ""
	}
	if len(lines) > limit {
		lines[limit] = "  …"
	}
	state := "optional"
	if body.Required {
		state = "required"
	}
	return "Request body (" + state + ")\n" + strings.Join(lines, "\n")
}

func bodyFieldHelp(schema *SchemaSpec, flags CatalogBodyFlags, p ParamSpec, field *SchemaSpec, name, target string) (string, string) {
	setter := "--" + flags.File + " <path>"
	segments, err := parsePath(target)
	if err != nil || sensitiveSchemaPath(schema, segments) || isSensitiveStringParam(p) || strings.ContainsAny(name, ".[]= ") {
		return setter, ""
	}
	if p.Flag != "" {
		setter = "--" + p.Flag
	} else {
		assignment := "'" + strings.ReplaceAll(target, "'", "'\\''") + "=<value>'"
		switch field.Type {
		case "string":
			setter = "--" + flags.SetStr + " " + assignment
		case "integer", "number", "boolean":
			setter = "--" + flags.Set + " " + assignment
		}
	}
	if len(field.Enum) == 0 {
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
