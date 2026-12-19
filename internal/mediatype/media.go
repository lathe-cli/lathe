package mediatype

import (
	"mime"
	"strings"
)

func Parse(value string) string {
	mediaType, _, err := mime.ParseMediaType(value)
	if err != nil {
		return ""
	}
	return mediaType
}

func IsMultipart(value string) bool {
	return Parse(value) == "multipart/form-data"
}

func Base(mediaType string) string {
	mt, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(mediaType)), ";")
	return strings.TrimSpace(mt)
}

func SupportsJSONBody(value string) bool {
	mt := Base(value)
	return mt == "" || mt == "application/json" || strings.HasSuffix(mt, "+json")
}
