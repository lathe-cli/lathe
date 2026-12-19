package mediatype

import (
	"mime"
	"strings"
)

const MultipartFormData = "multipart/form-data"

func Parse(value string) string {
	mediaType, _, err := mime.ParseMediaType(value)
	if err != nil {
		return ""
	}
	return mediaType
}

func IsMultipart(value string) bool {
	return Parse(value) == MultipartFormData
}

func baseType(mediaType string) string {
	mt, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(mediaType)), ";")
	return strings.TrimSpace(mt)
}

func HasJSONHint(value string) bool {
	base := baseType(value)
	return base == "application/json" || strings.HasSuffix(base, "+json")
}

func IsJSON(base string) bool {
	typ, subtype, ok := strings.Cut(base, "/")
	return ok && typ != "" && subtype != "+json" && HasJSONHint(base)
}

func SupportsJSONBody(value string) bool {
	return strings.TrimSpace(value) == "" || IsJSON(Parse(baseType(value)))
}
