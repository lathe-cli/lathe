package normalize

import (
	"errors"
	"fmt"
	"maps"
	"mime"
	"slices"
	"strings"

	"github.com/lathe-cli/lathe/pkg/runtime"
)

var errNestedObjectProperty = errors.New("nested objects are not supported")

var reservedBodyFlagNames = map[string]bool{
	"all":         true,
	"dry-run":     true,
	"file":        true,
	"max-pages":   true,
	"output-file": true,
	"set":         true,
	"set-str":     true,
	"stream":      true,
	"version":     true,
	"wait":        true,
}

func ExpandJSONBodyFlags(spec runtime.CommandSpec) ([]runtime.ParamSpec, []string, error) {
	if spec.RequestBody == nil {
		return nil, nil, fmt.Errorf("command has no request body")
	}
	if spec.RequestBody.Template != "" {
		return nil, nil, fmt.Errorf("GraphQL request templates cannot enable body flags")
	}
	mediaType, _, err := mime.ParseMediaType(spec.RequestBody.MediaType)
	if spec.RequestBody.MediaType != "" && err != nil {
		return nil, nil, fmt.Errorf("request body media type: %w", err)
	}
	if mediaType == "" {
		mediaType = spec.RequestBody.MediaType
	}
	if isMultipartMediaType(mediaType) || hasFormDataParams(spec.Params) {
		return nil, nil, fmt.Errorf("multipart request bodies cannot enable body flags")
	}
	if !runtimeJSONBodyMediaType(mediaType) {
		return nil, nil, fmt.Errorf("request body media type %q cannot enable body flags", spec.RequestBody.MediaType)
	}
	schema := spec.RequestBody.Schema
	if schema == nil {
		return nil, nil, fmt.Errorf("request body schema is required")
	}
	if err := rejectUnsupportedJSONBodySchema(schema, true); err != nil {
		return nil, nil, err
	}
	existing := map[string]bool{}
	for _, param := range spec.Params {
		existing[param.Flag] = true
		existing[param.Name] = true
		for _, alias := range param.Aliases {
			existing[alias] = true
		}
	}
	topFlags := map[string]bool{}
	for key, field := range schema.Properties {
		if _, err := jsonBodyFlagGoType(field); err == nil {
			topFlags[camelToKebab(key)] = true
		}
	}
	var out []runtime.ParamSpec
	var setOnly []string
	seenFlags := map[string]string{}
	var collect func(*runtime.SchemaSpec, string, bool) error
	collect = func(object *runtime.SchemaSpec, prefix string, parentRequired bool) error {
		for _, key := range slices.Sorted(maps.Keys(object.Properties)) {
			property := object.Properties[key]
			name := prefix + key
			required := parentRequired && slices.Contains(object.Required, key)
			goType, err := jsonBodyFlagGoType(property)
			if prefix != "" && (key == "" || strings.ContainsAny(key, ".[]=")) {
				setOnly = append(setOnly, name)
				continue
			}
			if errors.Is(err, errNestedObjectProperty) && property.Type != "array" && len(property.Properties) > 0 && key != "" && !strings.ContainsAny(key, ".[]=") {
				if err := collect(property, name+".", required && !property.Nullable); err != nil {
					return err
				}
				continue
			}
			if errors.Is(err, errNestedObjectProperty) || prefix != "" && err != nil {
				setOnly = append(setOnly, name)
				continue
			}
			if err != nil {
				return fmt.Errorf("property %q: %w", name, err)
			}
			flag := camelToKebab(name)
			if prefix != "" {
				flag = shellFlagName(strings.ReplaceAll(flag, ".", "-"))
				_, literal := schema.Properties[name]
				if literal || flag == "" || topFlags[flag] || seenFlags[flag] != "" || existing[flag] || existing[name] || reservedBodyFlagNames[flag] || reservedParamFlagNames[flag] {
					setOnly = append(setOnly, name)
					continue
				}
			}
			if flag == "" {
				return fmt.Errorf("property %q does not produce a flag name", name)
			}
			if reservedBodyFlagNames[flag] || reservedParamFlagNames[flag] {
				return fmt.Errorf("property %q flag %q conflicts with a reserved flag", name, flag)
			}
			if existing[flag] || existing[name] {
				return fmt.Errorf("property %q flag %q conflicts with an existing parameter", name, flag)
			}
			if prior, ok := seenFlags[flag]; ok {
				return fmt.Errorf("properties %q and %q produce the same flag %q", prior, name, flag)
			}
			seenFlags[flag] = name
			out = append(out, runtime.ParamSpec{
				Name:       name,
				NestedBody: prefix != "",
				Flag:       flag,
				In:         runtime.InBody,
				GoType:     goType,
				Help:       jsonBodyFlagHelp(name, property, required),
				Required:   required,
				Enum:       append([]string(nil), property.Enum...),
				ItemEnum:   jsonBodyItemEnum(property),
				Format:     property.Format,
			})
		}
		return nil
	}
	if err := collect(schema, "", true); err != nil {
		return nil, nil, err
	}
	if len(out) == 0 {
		return nil, nil, fmt.Errorf("no body properties support typed flags (nested object fields: %s); use --set, --set-str, or --file", strings.Join(setOnly, ", "))
	}
	return out, setOnly, nil
}

func ValidateJSONBodyFlagParams(spec runtime.CommandSpec) error {
	hasBodyFlags := false
	for _, param := range spec.Params {
		if param.In == runtime.InBody {
			hasBodyFlags = true
			break
		}
	}
	if !hasBodyFlags {
		return nil
	}
	if err := runtime.ValidateParamFlags(spec.Params); err != nil {
		return err
	}
	for _, param := range spec.Params {
		names := append([]string{param.Flag}, param.Aliases...)
		for _, name := range names {
			if name == "" {
				continue
			}
			if param.In == runtime.InBody && (reservedBodyFlagNames[name] || reservedParamFlagNames[name]) {
				return fmt.Errorf("body property %q flag %q conflicts with a reserved flag", param.Name, name)
			}
		}
	}
	return nil
}

func jsonBodyFlagGoType(schema *runtime.SchemaSpec) (string, error) {
	if schema == nil {
		return "", fmt.Errorf("schema is required")
	}
	if schema.Type == "" && len(schema.AnyOf) == 2 && len(schema.OneOf) == 0 && len(schema.AllOf) == 0 {
		first, second := schema.AnyOf[0], schema.AnyOf[1]
		if first != nil && second != nil &&
			(first.Type == "string" && second.Type == "integer" ||
				second.Type == "string" && (first.Type == "integer" || first.Type == "number")) {
			return jsonBodyFlagGoType(first)
		}
	}
	if err := rejectUnsupportedJSONBodySchema(schema, false); err != nil {
		return "", err
	}
	switch schema.Type {
	case "string":
		return "string", nil
	case "integer":
		return "int64", nil
	case "number":
		return "float64", nil
	case "boolean":
		return "bool", nil
	case "array":
		if schema.Items == nil {
			return "", fmt.Errorf("array items are required")
		}
		itemType, err := jsonBodyFlagGoType(schema.Items)
		if err != nil {
			return "", err
		}
		if strings.HasPrefix(itemType, "[]") {
			return "", fmt.Errorf("nested arrays are not supported")
		}
		return "[]" + itemType, nil
	default:
		return "", fmt.Errorf("unsupported type %q", schema.Type)
	}
}

func rejectUnsupportedJSONBodySchema(schema *runtime.SchemaSpec, root bool) error {
	if schema == nil {
		return fmt.Errorf("schema is required")
	}
	if schema.Ref != "" && schema.Type == "" && len(schema.Properties) == 0 && schema.Items == nil {
		return fmt.Errorf("unresolved schema refs are not supported")
	}
	if len(schema.AnyOf) > 0 || len(schema.OneOf) > 0 || len(schema.AllOf) > 0 {
		return fmt.Errorf("oneOf/anyOf/allOf is not supported")
	}
	if schema.AdditionalProperties != nil && (schema.AdditionalProperties.Allowed || schema.AdditionalProperties.Schema != nil) {
		return fmt.Errorf("maps are not supported")
	}
	if root {
		if schema.Type != "object" {
			return fmt.Errorf("request body must be a JSON object")
		}
		if len(schema.Properties) == 0 {
			return fmt.Errorf("request body object has no properties")
		}
		return nil
	}
	if schema.Type == "object" || len(schema.Properties) > 0 {
		return errNestedObjectProperty
	}
	return nil
}

func jsonBodyFlagHelp(name string, schema *runtime.SchemaSpec, required bool) string {
	base := name
	if schema != nil && strings.TrimSpace(schema.Description) != "" {
		base = firstLine(schema.Description)
	}
	parts := []string{"body"}
	if required {
		parts = append(parts, "required")
	}
	if schema != nil && schema.Format != "" {
		parts = append(parts, schema.Format)
	}
	if schema != nil && len(schema.Enum) > 0 {
		parts = append(parts, "one of: "+strings.Join(schema.Enum, "|"))
	}
	if items := jsonBodyItemEnum(schema); len(items) > 0 {
		parts = append(parts, "items one of: "+strings.Join(items, "|"))
	}
	return fmt.Sprintf("%s (%s)", base, strings.Join(parts, ", "))
}

func jsonBodyItemEnum(schema *runtime.SchemaSpec) []string {
	if schema == nil || schema.Type != "array" || schema.Items == nil {
		return nil
	}
	return append([]string(nil), schema.Items.Enum...)
}

func runtimeJSONBodyMediaType(mediaType string) bool {
	mt, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(mediaType)), ";")
	mt = strings.TrimSpace(mt)
	return mt == "" || mt == "application/json" || strings.HasSuffix(mt, "+json")
}

func isMultipartMediaType(mediaType string) bool {
	mt, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(mediaType)), ";")
	return strings.TrimSpace(mt) == "multipart/form-data"
}

func hasFormDataParams(params []runtime.ParamSpec) bool {
	for _, param := range params {
		if param.In == runtime.InFormData {
			return true
		}
	}
	return false
}
