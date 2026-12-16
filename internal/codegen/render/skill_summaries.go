package render

import (
	"strings"

	"github.com/lathe-cli/lathe/pkg/runtime"
)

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
	if body.EmptyObject {
		state = "optional (defaults to `{}`)"
	} else if body.Required {
		state = "required"
	}
	if body.Template != "" {
		merge := body.MergePath
		if merge == "" {
			return state + "; templated body, set inputs at the document root with --set/--set-str/--file"
		}
		return state + "; templated body, pass paths relative to `" + referenceCode(merge) + "` (without the `" + referenceCode(merge) + ".` prefix) to --set/--set-str, or a JSON object for `" + referenceCode(merge) + "` to --file"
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
