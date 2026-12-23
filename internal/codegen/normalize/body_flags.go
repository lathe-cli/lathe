package normalize

import (
	"errors"
	"fmt"
	"maps"
	"mime"
	"path"
	"slices"
	"strings"

	"github.com/lathe-cli/lathe/internal/mediatype"
	"github.com/lathe-cli/lathe/pkg/runtime"
)

var (
	errNestedObjectProperty = errors.New("nested objects are not supported")
	errRecursiveSchemaRef   = errors.New("recursive schema references are not supported")
)

const (
	maxAutoBodyFlagRefDepth    = 2
	maxAutoBodyFlagObjectProps = 64
	maxAutoBodyFlags           = 64
)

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
	return expandJSONBodyFlags(spec, nil, false)
}

func ExpandJSONBodyFlagsWithPaths(spec runtime.CommandSpec, allowedPaths []string) ([]runtime.ParamSpec, []string, error) {
	return expandJSONBodyFlags(spec, allowedPaths, false)
}

func ExpandJSONBodyFlagsSubset(spec runtime.CommandSpec, allowedPaths []string) ([]runtime.ParamSpec, []string, error) {
	return expandJSONBodyFlags(spec, allowedPaths, true)
}

func MatchesBodyFlagPattern(pattern, fieldPath string) bool {
	return matchesBodyFlagPatterns([]string{pattern}, fieldPath)
}

func expandJSONBodyFlags(spec runtime.CommandSpec, allowedPaths []string, subset bool) ([]runtime.ParamSpec, []string, error) {
	for _, pat := range allowedPaths {
		if _, err := path.Match(strings.ReplaceAll(pat, ".", "/"), ""); err != nil {
			return nil, nil, fmt.Errorf("invalid body.flags pattern %q: %w", pat, err)
		}
	}
	if spec.RequestBody == nil {
		if subset {
			return nil, nil, nil
		}
		return nil, nil, fmt.Errorf("command has no request body")
	}
	if spec.RequestBody.Template != "" {
		if subset {
			return nil, nil, nil
		}
		return nil, nil, fmt.Errorf("GraphQL request templates cannot enable body flags")
	}
	mediaType, _, err := mime.ParseMediaType(spec.RequestBody.MediaType)
	if spec.RequestBody.MediaType != "" && err != nil {
		if subset {
			return nil, nil, nil
		}
		return nil, nil, fmt.Errorf("request body media type: %w", err)
	}
	if mediaType == "" {
		mediaType = spec.RequestBody.MediaType
	}
	if mediaType == mediatype.MultipartFormData || HasFormDataParams(spec.Params) {
		if subset {
			return nil, nil, nil
		}
		return nil, nil, fmt.Errorf("multipart request bodies cannot enable body flags")
	}
	if !mediatype.SupportsJSONBody(mediaType) {
		if subset {
			return nil, nil, nil
		}
		return nil, nil, fmt.Errorf("request body media type %q cannot enable body flags", spec.RequestBody.MediaType)
	}
	if spec.RequestBody.Schema == nil {
		if subset {
			return nil, nil, nil
		}
		return nil, nil, fmt.Errorf("request body schema is required")
	}
	defs := spec.RequestBody.Defs
	schema := runtime.ResolveSchema(spec.RequestBody.Schema, defs)
	if err := rejectUnsupportedJSONBodySchema(schema, defs, true); err != nil {
		if subset {
			return nil, nil, nil
		}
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
		if _, err := jsonBodyFlagGoType(field, defs); err == nil {
			topFlags[camelToKebab(key)] = true
		}
	}
	var out []runtime.ParamSpec
	nestedFlags := 0
	var setOnly []string
	setOnlySeen := map[string]bool{}
	addSetOnly := func(name string) {
		if name == "" || setOnlySeen[name] {
			return
		}
		setOnlySeen[name] = true
		setOnly = append(setOnly, name)
	}
	seenFlags := map[string]string{}
	matchedPatterns := make(map[string]bool, len(allowedPaths))
	onStack := map[string]bool{}
	for _, ref := range schemaRefNames(spec.RequestBody.Schema, defs) {
		onStack[ref] = true
	}
	onStackNodes := map[*runtime.SchemaSpec]bool{}
	if spec.RequestBody.Schema != nil {
		onStackNodes[spec.RequestBody.Schema] = true
	}
	var firstTopErr error
	var collect func(*runtime.SchemaSpec, string, bool, int) (bool, error)
	collect = func(object *runtime.SchemaSpec, prefix string, parentRequired bool, refDepth int) (bool, error) {
		skippedAny := false
		skipField := func(name string) {
			skippedAny = true
			if prefix == "" {
				addSetOnly(name)
			}
		}
		for _, key := range slices.Sorted(maps.Keys(object.Properties)) {
			rawProperty := object.Properties[key]
			property := runtime.ResolveSchema(rawProperty, defs)
			name := prefix + key
			required := parentRequired && slices.Contains(object.Required, key)
			if len(allowedPaths) > 0 {
				exactMatch := matchesBodyFlagPatterns(allowedPaths, name)
				canDescend := canDescendBodyFlagPatterns(allowedPaths, name)
				if !exactMatch && !canDescend {
					skipField(name)
					continue
				}
				if canDescend && property != nil && property.Type != "array" && len(property.Properties) > 0 && key != "" && !strings.ContainsAny(key, ".[]=") {
					refs := schemaRefNames(rawProperty, defs)
					if (rawProperty != nil && onStackNodes[rawProperty]) || slices.ContainsFunc(refs, func(ref string) bool { return onStack[ref] }) {
						skipField(name)
						continue
					}
					if rawProperty != nil {
						onStackNodes[rawProperty] = true
					}
					for _, ref := range refs {
						onStack[ref] = true
					}
					childSkipped, err := collect(property, name+".", required && !property.Nullable, refDepth)
					if rawProperty != nil {
						delete(onStackNodes, rawProperty)
					}
					for _, ref := range refs {
						delete(onStack, ref)
					}
					if err != nil {
						return false, err
					}
					if childSkipped {
						skipField(name)
					}
					continue
				}
				if !exactMatch {
					skipField(name)
					continue
				}
			}
			if (len(allowedPaths) == 0 || subset) && prefix != "" && nestedFlags >= maxAutoBodyFlags {
				addSetOnly(name)
				continue
			}
			goType, err := jsonBodyFlagGoType(rawProperty, defs)
			if prefix != "" && (key == "" || strings.ContainsAny(key, ".[]=")) {
				addSetOnly(name)
				continue
			}
			if errors.Is(err, errNestedObjectProperty) && property != nil && property.Type != "array" && len(property.Properties) > 0 && key != "" && !strings.ContainsAny(key, ".[]=") {
				if len(allowedPaths) > 0 {
					skipField(name)
					continue
				}
				refs := schemaRefNames(rawProperty, defs)
				nextRefDepth := refDepth
				if rawProperty != nil && runtime.SchemaDefName(rawProperty.Ref) != "" {
					nextRefDepth++
				}
				if (rawProperty != nil && onStackNodes[rawProperty]) || slices.ContainsFunc(refs, func(ref string) bool { return onStack[ref] }) || nextRefDepth > maxAutoBodyFlagRefDepth || len(property.Properties) > maxAutoBodyFlagObjectProps || nestedFlags >= maxAutoBodyFlags {
					addSetOnly(name)
					continue
				}
				if rawProperty != nil {
					onStackNodes[rawProperty] = true
				}
				for _, ref := range refs {
					onStack[ref] = true
				}
				_, cerr := collect(property, name+".", required && !property.Nullable, nextRefDepth)
				if rawProperty != nil {
					delete(onStackNodes, rawProperty)
				}
				for _, ref := range refs {
					delete(onStack, ref)
				}
				if cerr != nil {
					return false, cerr
				}
				continue
			}
			if errors.Is(err, errNestedObjectProperty) || prefix != "" && err != nil {
				if len(allowedPaths) > 0 && prefix != "" {
					skippedAny = true
				} else {
					addSetOnly(name)
				}
				continue
			}
			if err != nil {
				if len(allowedPaths) > 0 && !subset {
					return false, fmt.Errorf("property %q: %w", name, err)
				}
				if firstTopErr == nil {
					firstTopErr = fmt.Errorf("property %q: %w", name, err)
				}
				addSetOnly(name)
				continue
			}
			flag := camelToKebab(name)
			if prefix != "" {
				flag = shellFlagName(strings.ReplaceAll(flag, ".", "-"))
				_, literal := schema.Properties[name]
				if literal || flag == "" || topFlags[flag] || seenFlags[flag] != "" || existing[flag] || existing[name] || reservedBodyFlagNames[flag] || reservedParamFlagNames[flag] {
					addSetOnly(name)
					continue
				}
			}
			if subset && (flag == "" || reservedBodyFlagNames[flag] || reservedParamFlagNames[flag] || existing[flag] || existing[name] || seenFlags[flag] != "") {
				addSetOnly(name)
				continue
			}
			if flag == "" {
				return false, fmt.Errorf("property %q does not produce a flag name", name)
			}
			if reservedBodyFlagNames[flag] || reservedParamFlagNames[flag] {
				return false, fmt.Errorf("property %q flag %q conflicts with a reserved flag", name, flag)
			}
			if existing[flag] || existing[name] {
				return false, fmt.Errorf("property %q flag %q conflicts with an existing parameter", name, flag)
			}
			if prior, ok := seenFlags[flag]; ok {
				return false, fmt.Errorf("properties %q and %q produce the same flag %q", prior, name, flag)
			}
			seenFlags[flag] = name
			if len(allowedPaths) > 0 {
				markMatchedBodyFlagPatterns(allowedPaths, name, matchedPatterns)
			}
			if prefix != "" {
				nestedFlags++
			}
			out = append(out, runtime.ParamSpec{
				Name:       name,
				NestedBody: prefix != "",
				Flag:       flag,
				In:         runtime.InBody,
				GoType:     goType,
				Help:       jsonBodyFlagHelp(name, property, required),
				Required:   required,
				Enum:       append([]string(nil), property.Enum...),
				ItemEnum:   jsonBodyItemEnum(rawProperty, defs),
				Format:     property.Format,
			})
		}
		return skippedAny, nil
	}
	if _, err := collect(schema, "", true, 0); err != nil {
		return nil, nil, err
	}
	if subset {
		if len(out) == 0 {
			return nil, nil, nil
		}
		return out, setOnly, nil
	}
	for _, pat := range allowedPaths {
		if !matchedPatterns[pat] {
			return nil, nil, fmt.Errorf("body.flags pattern %q matched no supported body properties", pat)
		}
	}
	if len(out) == 0 {
		if firstTopErr != nil {
			return nil, nil, firstTopErr
		}
		return nil, nil, fmt.Errorf("no body properties support typed flags (nested object fields: %s); use --set, --set-str, or --file", strings.Join(setOnly, ", "))
	}
	return out, setOnly, nil
}

func matchesBodyFlagPatterns(patterns []string, fieldPath string) bool {
	target := strings.ReplaceAll(fieldPath, ".", "/")
	for _, pat := range patterns {
		if m, err := path.Match(strings.ReplaceAll(pat, ".", "/"), target); err == nil && m {
			return true
		}
	}
	return false
}

func markMatchedBodyFlagPatterns(patterns []string, fieldPath string, matched map[string]bool) {
	target := strings.ReplaceAll(fieldPath, ".", "/")
	for _, pat := range patterns {
		if m, err := path.Match(strings.ReplaceAll(pat, ".", "/"), target); err == nil && m {
			matched[pat] = true
		}
	}
}

func canDescendBodyFlagPatterns(patterns []string, prefix string) bool {
	prefixSegs := strings.Split(prefix, ".")
	for _, pat := range patterns {
		patSegs := strings.Split(pat, ".")
		if len(patSegs) <= len(prefixSegs) {
			continue
		}
		allMatch := true
		for i := range prefixSegs {
			m, err := path.Match(patSegs[i], prefixSegs[i])
			if err != nil || !m {
				allMatch = false
				break
			}
		}
		if allMatch {
			return true
		}
	}
	return false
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

func schemaRefNames(schema *runtime.SchemaSpec, defs map[string]*runtime.SchemaSpec) []string {
	activeNodes := map[*runtime.SchemaSpec]bool{}
	activeRefs := map[string]bool{}
	_, _, _ = resolveJSONBodySchema(schema, defs, activeNodes, activeRefs)
	return slices.Sorted(maps.Keys(activeRefs))
}

func resolveJSONBodySchema(schema *runtime.SchemaSpec, defs map[string]*runtime.SchemaSpec, activeNodes map[*runtime.SchemaSpec]bool, activeRefs map[string]bool) (*runtime.SchemaSpec, map[string]*runtime.SchemaSpec, error) {
	cur := schema
	for cur != nil {
		if activeNodes[cur] {
			return nil, defs, errRecursiveSchemaRef
		}
		activeNodes[cur] = true
		if len(cur.Defs) > 0 && len(defs) == 0 {
			defs = cur.Defs
		}
		if cur.Ref != "" {
			name := runtime.SchemaDefName(cur.Ref)
			if name == "" {
				break
			}
			if activeRefs[name] {
				return nil, defs, errRecursiveSchemaRef
			}
			target := defs[name]
			if target == nil {
				break
			}
			activeRefs[name] = true
			cur = target
			continue
		}
		if cur.Type == "" && len(cur.Properties) == 0 && len(cur.PatternProperties) == 0 && cur.Not == nil && cur.Items == nil && len(cur.AllOf) == 1 {
			cur = cur.AllOf[0]
			continue
		}
		break
	}
	return cur, defs, nil
}

func selectJSONBodyAnyOfBranch(schema *runtime.SchemaSpec, defs map[string]*runtime.SchemaSpec, allowStringNumberUnion bool) (*runtime.SchemaSpec, error) {
	if schema.Type != "" || len(schema.AnyOf) != 2 || len(schema.OneOf) != 0 || len(schema.AllOf) != 0 {
		return nil, nil
	}
	first, _, firstErr := resolveJSONBodySchema(schema.AnyOf[0], defs, map[*runtime.SchemaSpec]bool{}, map[string]bool{})
	second, _, secondErr := resolveJSONBodySchema(schema.AnyOf[1], defs, map[*runtime.SchemaSpec]bool{}, map[string]bool{})
	if secondErr == nil && second != nil && second.Type == "null" {
		if firstErr != nil {
			return nil, firstErr
		}
		if first != nil {
			return schema.AnyOf[0], nil
		}
	}
	if firstErr == nil && first != nil && first.Type == "null" {
		if secondErr != nil {
			return nil, secondErr
		}
		if second != nil {
			return schema.AnyOf[1], nil
		}
	}
	if allowStringNumberUnion && firstErr == nil && secondErr == nil && first != nil && second != nil {
		if first.Type == "string" && second.Type == "integer" ||
			second.Type == "string" && (first.Type == "integer" || first.Type == "number") {
			return schema.AnyOf[0], nil
		}
	}
	return nil, nil
}

func jsonBodyFlagGoType(schema *runtime.SchemaSpec, defs map[string]*runtime.SchemaSpec) (string, error) {
	return jsonBodyFlagGoTypeWithVisited(schema, defs, map[*runtime.SchemaSpec]bool{}, map[string]bool{})
}

func jsonBodyFlagGoTypeWithVisited(schema *runtime.SchemaSpec, defs map[string]*runtime.SchemaSpec, activeNodes map[*runtime.SchemaSpec]bool, activeRefs map[string]bool) (string, error) {
	var err error
	schema, defs, err = resolveJSONBodySchema(schema, defs, activeNodes, activeRefs)
	if err != nil {
		return "", err
	}
	if schema == nil {
		return "", fmt.Errorf("schema is required")
	}
	branch, err := selectJSONBodyAnyOfBranch(schema, defs, true)
	if err != nil {
		return "", err
	}
	if branch != nil {
		return jsonBodyFlagGoTypeWithVisited(branch, defs, activeNodes, activeRefs)
	}
	if err := rejectUnsupportedJSONBodySchema(schema, defs, false); err != nil {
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
		itemType, err := jsonBodyFlagGoTypeWithVisited(schema.Items, defs, activeNodes, activeRefs)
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

func rejectUnsupportedJSONBodySchema(schema *runtime.SchemaSpec, defs map[string]*runtime.SchemaSpec, root bool) error {
	schema = runtime.ResolveSchema(schema, defs)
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
	return fmt.Sprintf("%s (%s)", base, strings.Join(parts, ", "))
}

func unwrapNullableJSONBodySchema(schema *runtime.SchemaSpec, defs map[string]*runtime.SchemaSpec) (*runtime.SchemaSpec, map[string]*runtime.SchemaSpec, bool) {
	activeNodes := map[*runtime.SchemaSpec]bool{}
	activeRefs := map[string]bool{}
	cur := schema
	for cur != nil {
		var err error
		cur, defs, err = resolveJSONBodySchema(cur, defs, activeNodes, activeRefs)
		if err != nil {
			return nil, defs, false
		}
		if cur == nil {
			return nil, defs, true
		}
		branch, err := selectJSONBodyAnyOfBranch(cur, defs, false)
		if err != nil {
			return nil, defs, false
		}
		if branch != nil {
			cur = branch
			continue
		}
		break
	}
	return cur, defs, true
}

func jsonBodyItemEnum(schema *runtime.SchemaSpec, defs map[string]*runtime.SchemaSpec) []string {
	resolved, defs, ok := unwrapNullableJSONBodySchema(schema, defs)
	if !ok || resolved == nil || resolved.Type != "array" || resolved.Items == nil {
		return nil
	}
	items, _, err := resolveJSONBodySchema(resolved.Items, defs, map[*runtime.SchemaSpec]bool{}, map[string]bool{})
	if err != nil || items == nil {
		return nil
	}
	return append([]string(nil), items.Enum...)
}

func HasFormDataParams(params []runtime.ParamSpec) bool {
	for _, param := range params {
		if param.In == runtime.InFormData {
			return true
		}
	}
	return false
}
