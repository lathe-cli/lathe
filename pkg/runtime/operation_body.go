package runtime

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

func supportsJSONBodyBuilder(mediaType string) bool {
	mt, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(mediaType)), ";")
	mt = strings.TrimSpace(mt)
	return mt == "" || mt == "application/json" || strings.HasSuffix(mt, "+json")
}

func resolveOperationBody(s CommandSpec, input OperationInput, form url.Values, files map[string][]string, vars map[string]any) (any, error) {
	if isMultipartMediaType(requestBodyMediaType(s)) {
		if input.HasFile || len(input.BodySets) > 0 || len(input.BodyStringSets) > 0 || len(input.bodyValues) > 0 {
			cause := bodyUsageDetail("multipart request bodies accept only part flags; do not pass --%[1]s, --%[2]s, or --%[3]s")
			err := NewError(CodeUsage, ExitUsage, "multipart request bodies accept only part flags", "run the command with --help and correct the arguments", cause)
			err.Detail = sanitizeErrorDetail(cause.Error())
			return nil, err
		}
		if len(form) == 0 && len(files) == 0 && (s.RequestBody == nil || !s.RequestBody.Required) {
			return nil, nil
		}
		return multipartForm{Fields: form, Files: files, ContentTypes: formDataContentTypes(s.Params)}, nil
	}
	if len(files) > 0 {
		return multipartForm{Fields: form, Files: files, ContentTypes: formDataContentTypes(s.Params)}, nil
	}
	if len(form) > 0 {
		return form, nil
	}
	if s.RequestBody == nil {
		return nil, nil
	}
	if s.RequestBody.Template != "" {
		var varFlags []ParamSpec
		for _, p := range s.Params {
			if p.In == InVariable && operationChanged(input, p) {
				varFlags = append(varFlags, p)
			}
		}
		return buildEnvelopeBody(s, s.RequestBody.Template, s.RequestBody.MergePath, vars, varFlags, input.BodySets, input.BodyStringSets, input.FileBody, input.HasFile, input.bodyValues...)
	}
	hasSets := len(input.BodySets) > 0 || len(input.BodyStringSets) > 0 || len(input.bodyValues) > 0
	flagBody, flagFields, err := jsonBodyFromFlags(s, input)
	if err != nil {
		return nil, err
	}
	if input.HasFile && (hasSets || len(flagFields) > 0) {
		return nil, bodyUsageDetail("--%[1]s cannot be combined with --%[2]s, --%[3]s, or body flags")
	}
	if len(s.RequestBody.Preset) > 0 || len(flagFields) > 0 || (hasJSONBodyFlags(s.Params) && hasSets) {
		if input.HasFile {
			value, err := decodeNumberPreserving(input.FileBody)
			object, ok := value.(map[string]any)
			if err != nil || !ok {
				return nil, bodyUsageDetail("--%[1]s must contain a JSON object")
			}
			flagBody = object
		}
		if !supportsJSONBodyBuilder(s.RequestBody.MediaType) {
			return nil, bodyUsageDetail("request body media type %[4]s requires --%[1]s; --%[2]s and --%[3]s only support JSON request bodies", s.RequestBody.MediaType)
		}
		if err := mergeJSONBodySets(flagBody, flagFields, input.BodySets, input.BodyStringSets, input.bodyValues...); err != nil {
			return nil, err
		}
		if len(s.RequestBody.Preset) > 0 {
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(s.RequestBody.Preset, &fields); err != nil {
				return nil, err
			}
			for key, value := range fields {
				if _, exists := flagBody[key]; exists {
					return nil, bodyUsageDetail("shortcut fixes body field %[4]q", key)
				}
				flagBody[key] = value
			}
		}
		return json.Marshal(flagBody)
	}
	switch {
	case hasSets:
		if !supportsJSONBodyBuilder(s.RequestBody.MediaType) {
			return nil, bodyUsageDetail("request body media type %[4]s requires --%[1]s; --%[2]s and --%[3]s only support JSON request bodies", s.RequestBody.MediaType)
		}
		return buildBodyFromSet(input.BodySets, input.BodyStringSets, input.bodyValues...)
	case input.HasFile:
		return input.FileBody, nil
	case s.RequestBody.EmptyObject && supportsJSONBodyBuilder(s.RequestBody.MediaType):
		return []byte("{}"), nil
	case s.RequestBody.Required:
		if !supportsJSONBodyBuilder(s.RequestBody.MediaType) {
			return nil, bodyUsageDetail("request body media type %[4]s requires --%[1]s", s.RequestBody.MediaType)
		}
		if hasJSONBodyFlags(s.Params) {
			return nil, bodyUsageDetail("request body required: pass --%[1]s, --%[2]s, --%[3]s, or a body flag")
		}
		return nil, bodyUsageDetail("request body required: pass --%[1]s, --%[2]s, or --%[3]s")
	default:
		return nil, nil
	}
}

func requestBodyMediaType(s CommandSpec) string {
	if s.RequestBody == nil {
		return ""
	}
	return s.RequestBody.MediaType
}

func hasFormDataParams(params []ParamSpec) bool {
	for _, param := range params {
		if param.In == InFormData {
			return true
		}
	}
	return false
}

func formDataContentTypes(params []ParamSpec) map[string]string {
	var out map[string]string
	for _, param := range params {
		if param.In != InFormData || param.ContentType == "" {
			continue
		}
		if out == nil {
			out = map[string]string{}
		}
		out[param.Name] = param.ContentType
	}
	return out
}

func validateRequiredVariableParams(s CommandSpec, body any) error {
	if s.RequestBody == nil {
		return nil
	}
	required := make([]ParamSpec, 0)
	for _, p := range s.Params {
		if p.In == InVariable && p.Required && p.Default == "" {
			required = append(required, p)
		}
	}
	if len(required) == 0 {
		return nil
	}
	raw, ok := body.([]byte)
	if !ok || len(raw) == 0 {
		return missingBodyFieldError(required[0].Name)
	}
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return fmt.Errorf("validate request body: %w", err)
	}
	for _, p := range required {
		v, ok := getNestedPath(doc, joinBodyPath(s.RequestBody.MergePath, p.Name))
		if !ok || v == nil {
			return missingBodyFieldError(p.Name)
		}
	}
	return nil
}

func validateRequiredBodyParams(s CommandSpec, body any) error {
	if body == nil {
		return nil
	}
	required := make([]ParamSpec, 0)
	for _, p := range s.Params {
		if p.In == InBody && p.Required && p.Default == "" {
			required = append(required, p)
		}
	}
	setOnlyRequired := requiredSetOnlyFields(s)
	if len(required) == 0 && len(setOnlyRequired) == 0 {
		return nil
	}
	value, err := requestBodyJSONValue(body)
	if err != nil {
		return fmt.Errorf("validate request body: %w", err)
	}
	doc, _ := value.(map[string]any)
	for _, p := range required {
		_, ok := doc[p.Name]
		if p.NestedBody {
			_, ok = getNestedPath(doc, p.Name)
		}
		if !ok {
			return missingBodyFieldError(p.Name)
		}
	}
	setOnlyDoc := doc
	if s.RequestBody != nil && s.RequestBody.Template != "" && s.RequestBody.MergePath != "" {
		if sub, ok := getNestedPath(value, s.RequestBody.MergePath); ok {
			setOnlyDoc, _ = sub.(map[string]any)
		} else {
			setOnlyDoc = nil
		}
	}
	for _, name := range setOnlyRequired {
		if _, ok := setOnlyDoc[name]; !ok {
			return missingBodyFieldError(name)
		}
	}
	return nil
}

func requiredSetOnlyFields(s CommandSpec) []string {
	if s.RequestBody == nil || len(s.RequestBody.SetOnlyFields) == 0 || s.RequestBody.Schema == nil {
		return nil
	}
	schema := resolveSchema(s.RequestBody.Schema, s.RequestBody.Defs)
	if schema == nil {
		return nil
	}
	setOnly := make(map[string]bool, len(s.RequestBody.SetOnlyFields))
	for _, name := range s.RequestBody.SetOnlyFields {
		setOnly[name] = true
	}
	out := make([]string, 0)
	for _, name := range schema.Required {
		if setOnly[name] {
			out = append(out, name)
		}
	}
	return out
}

func missingBodyFieldError(name string) error {
	return WithUsageDetail(fmt.Errorf("required body field missing: %s", name), "missing required: "+name)
}
