package runtime

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"slices"
	"strings"

	"github.com/lathe-cli/lathe/internal/mediatype"
)

type OperationInput struct {
	Values         map[string]any
	Changed        map[string]bool
	FileBody       []byte
	HasFile        bool
	BodySets       []string
	BodyStringSets []string
	bodyValues     []bodyValue
}

type OperationOptions struct {
	Hostname    string
	HostSource  string
	Client      ClientOptions
	DryRun      bool
	PaginateAll bool
	MaxPages    int
	Wait        bool
}

type OperationResult struct {
	Data    []byte
	DryRun  *DryRunRequest
	Outcome string
}

const (
	OperationOutcomeCompleted = "completed"
	OperationOutcomePaused    = "paused"
)

func InvokeOperation(ctx context.Context, s CommandSpec, input OperationInput, opts OperationOptions) (OperationResult, error) {
	return invokeOperation(ctx, s, input, opts, operationOutput{})
}

type operationOutput struct {
	raw  io.Writer
	live io.Writer
}

func invokeOperation(ctx context.Context, s CommandSpec, input OperationInput, opts OperationOptions, output operationOutput) (OperationResult, error) {
	var err error
	input, err = canonicalOperationInput(s.Params, input)
	if err != nil {
		return OperationResult{}, err
	}
	path, body, clientOpts, err := resolveOperationRequest(s, input, opts.Client)
	if err != nil {
		return OperationResult{}, err
	}
	if opts.DryRun {
		out, err := buildDryRunRequest(ctx, s, opts.Hostname, opts.HostSource, path, body, clientOpts)
		if err != nil {
			return OperationResult{}, err
		}
		return OperationResult{DryRun: &out, Outcome: OperationOutcomeCompleted}, nil
	}
	if !securitySatisfied(s.Security, clientOpts.Auth, path, clientOpts.Headers) {
		return OperationResult{}, unsatisfiedSecurityError(opts.Hostname, s.Security)
	}
	resolved, err := resolveNames(ctx, s, input, opts)
	if err != nil {
		return OperationResult{}, err
	}
	if resolved {
		path, body, clientOpts, err = resolveOperationRequest(s, input, opts.Client)
		if err != nil {
			return OperationResult{}, err
		}
		if !securitySatisfied(s.Security, clientOpts.Auth, path, clientOpts.Headers) {
			return OperationResult{}, unsatisfiedSecurityError(opts.Hostname, s.Security)
		}
	}
	if s.RequestBody != nil && s.RequestBody.RuntimeSchema != nil {
		if err := validateRuntimeSchemaBody(ctx, s, input, body, opts); err != nil {
			return OperationResult{}, err
		}
	}

	var data []byte
	var redact func(string) string
	outcome := OperationOutcomeCompleted
	if opts.PaginateAll && s.Output.Pagination != nil {
		maxPages := opts.MaxPages
		if maxPages == 0 {
			maxPages = DefaultMaxPages
		}
		data, err = paginateAll(ctx, opts.Hostname, s.Method, path, body, clientOpts, *s.Output.Pagination, s.Output.ListPath, s.Output.ErrorPath, maxPages)
	} else if opts.Wait {
		var r *RawResult
		r, err = DoRawFull(ctx, opts.Hostname, s.Method, path, body, clientOpts)
		if err == nil && r.StatusCode == 202 {
			if loc := r.Header.Get("Location"); loc != "" {
				data, err = PollUntilDone(ctx, opts.Hostname, loc, clientOpts, DefaultPollTimeout, path)
				redact = r.redactCredential
			} else {
				err = paginationError(fmt.Errorf("the API accepted the operation without a polling Location. Completion is unknown"))
			}
		} else if err == nil {
			data = r.Body
			redact = r.redactCredential
		}
	} else if output.raw != nil {
		if s.Output.Binary {
			clientOpts.binaryContentGuard = true
		}
		_, err = doRawFull(ctx, opts.Hostname, s.Method, path, body, clientOpts, output.raw)
	} else if s.Output.Streaming != nil && s.Output.Streaming.Policy != nil && s.Output.Streaming.Policy.Collect != nil {
		var result *RawResult
		result, err = doRawFullConsume(ctx, opts.Hostname, s.Method, path, body, clientOpts, func(r io.Reader) ([]byte, error) {
			return collectStream(r, s.Output.Streaming, output.live, &outcome)
		})
		if err == nil {
			data = result.Body
			redact = result.redactCredential
		}
	} else {
		var result *RawResult
		result, err = DoRawFull(ctx, opts.Hostname, s.Method, path, body, clientOpts)
		if err == nil {
			data = result.Body
			redact = result.redactCredential
		}
	}
	if err != nil {
		return OperationResult{}, err
	}
	if output.raw == nil && output.live == nil && s.Output.ErrorPath != "" {
		if err := checkResponseErrorPath(data, s.Output.ErrorPath, redact); err != nil {
			return OperationResult{}, err
		}
	}
	if outcome == OperationOutcomeCompleted {
		if err := persistOperationContext(ctx, s, input, opts.Hostname); err != nil {
			return OperationResult{}, err
		}
	}
	return OperationResult{Data: data, Outcome: outcome}, nil
}

func checkResponseErrorPath(data []byte, errorPath string, redact func(string) string) error {
	if errorPath == "" || len(data) == 0 {
		return nil
	}
	doc, err := decodeNumberPreserving(data)
	if err != nil {
		return nil
	}
	raw, ok := getNestedPath(doc, errorPath)
	if !ok || raw == nil {
		return nil
	}
	errs, ok := raw.([]any)
	if !ok || len(errs) == 0 {
		return nil
	}
	var detail string
	switch first := errs[0].(type) {
	case string:
		detail = first
	case map[string]any:
		if msg, ok := first["message"].(string); ok {
			detail = msg
		}
	}
	if detail != "" {
		if redact != nil {
			detail = redact(detail)
		}
		detail = sanitizeErrorDetail(detail)
	}
	if detail == "" {
		detail = fmt.Sprintf("response reported %d error(s) at %s", len(errs), errorPath)
	}
	le := NewError(CodeAPIError, ExitAPIError, "API request failed", "inspect the API error detail and request inputs", fmt.Errorf("%s", detail))
	le.HTTP = &ErrorHTTPContext{Status: 200}
	le.Detail = detail
	return le
}

func validateOperationInput(s CommandSpec, input OperationInput) error {
	_, body, _, err := resolveOperationRequest(s, input, ClientOptions{})
	if err != nil {
		return err
	}
	if form, multipart := body.(multipartForm); multipart {
		for _, paths := range form.Files {
			for _, path := range paths {
				if path == "-" {
					continue
				}
				file, err := os.Open(path)
				if err != nil {
					return fmt.Errorf("read multipart file %q: %w", path, err)
				}
				info, statErr := file.Stat()
				closeErr := file.Close()
				if statErr != nil {
					return fmt.Errorf("read multipart file %q: %w", path, statErr)
				}
				if info.IsDir() {
					return fmt.Errorf("read multipart file %q: path is a directory", path)
				}
				if closeErr != nil {
					return fmt.Errorf("read multipart file %q: %w", path, closeErr)
				}
			}
		}
		return nil
	}
	_, _, err = encodeRequestBody(body)
	return err
}

func resolveOperationRequest(s CommandSpec, input OperationInput, clientOpts ClientOptions) (string, any, ClientOptions, error) {
	if anonymousOnly(s.Security) {
		clientOpts.Auth = nil
		clientOpts.RefreshAuth = nil
	}
	var err error
	input, err = canonicalOperationInput(s.Params, input)
	if err != nil {
		return "", nil, ClientOptions{}, err
	}
	if err := validateSensitiveBodySets(s, input.BodySets, input.BodyStringSets); err != nil {
		return "", nil, ClientOptions{}, err
	}

	if err := validateRequiredOperationParams(s, input); err != nil {
		return "", nil, ClientOptions{}, err
	}
	if err := validateOperationEnums(s, input); err != nil {
		return "", nil, ClientOptions{}, err
	}

	path := s.PathTpl
	var pairs []queryPair
	var cookies []string
	hdrs := map[string]string{}
	form := url.Values{}
	files := map[string][]string{}
	vars := map[string]any{}
	for _, p := range s.Params {
		if p.In == InBody || (p.In != InPath && !operationChanged(input, p)) {
			continue
		}
		v, present, err := operationValue(input, p)
		if err != nil {
			return "", nil, ClientOptions{}, err
		}
		if p.Resolve != nil {
			if name, lookup := strings.CutPrefix(operationStringValue(v), "name:"); lookup && strings.TrimSpace(name) == "" {
				return "", nil, ClientOptions{}, WithUsageDetail(fmt.Errorf("missing lookup name"), "supply a name after name:")
			}
		}
		switch p.In {
		case InPath:
			if !present {
				if p.Required {
					return "", nil, ClientOptions{}, invalidPathParamFault(p)
				}
				continue
			}
			value, err := pathParamValue(p, v)
			if err != nil {
				return "", nil, ClientOptions{}, err
			}
			path = strings.Replace(path, "{"+p.Name+"}", value, 1)
		case InHeader:
			hdrs[p.Name] = operationStringValue(v)
		case InCookie:
			cookies = append(cookies, p.Name+"="+cookieEscape(operationStringValue(v)))
		case InVariable:
			vars[p.Name] = v
		case InFormData:
			vs := operationStringValues(v)
			if vs == nil {
				vs = []string{operationStringValue(v)}
			}
			if p.Format == "binary" {
				files[p.Name] = append(files[p.Name], vs...)
			} else {
				for _, value := range vs {
					form.Add(p.Name, value)
				}
			}
		default:
			if p.In == InQuery && isSensitiveStringParam(p) {
				if clientOpts.sensitiveQueryParams == nil {
					clientOpts.sensitiveQueryParams = map[string]bool{}
				}
				clientOpts.sensitiveQueryParams[strings.ToLower(p.Name)] = true
			}
			paramPairs, err := queryParamPairs(p, v)
			if err != nil {
				return "", nil, ClientOptions{}, err
			}
			pairs = append(pairs, paramPairs...)
		}
	}
	if len(cookies) > 0 {
		hdrs["Cookie"] = strings.Join(cookies, "; ")
	}
	if len(pairs) > 0 {
		path = path + "?" + encodeQueryPairs(pairs)
	}

	body, err := resolveOperationBody(s, input, form, files, vars)
	if err != nil {
		return "", nil, ClientOptions{}, err
	}
	if err := validateSetBodyPaths(s, input.BodySets, input.BodyStringSets); err != nil {
		return "", nil, ClientOptions{}, err
	}
	if err := validateStaticBodySchema(s, body); err != nil {
		return "", nil, ClientOptions{}, err
	}
	if err := validateRequiredVariableParams(s, body); err != nil {
		return "", nil, ClientOptions{}, err
	}
	if err := validateRequiredBodyParams(s, body); err != nil {
		return "", nil, ClientOptions{}, err
	}
	if body != nil && s.RequestBody != nil && s.RequestBody.MediaType != "" && !mediatype.IsMultipart(s.RequestBody.MediaType) {
		hdrs["Content-Type"] = s.RequestBody.MediaType
	}

	if err := validateSecurityHeaders(s.Security, hdrs); err != nil {
		return "", nil, ClientOptions{}, err
	}
	clientOpts.sensitiveHeaders = sensitiveHeadersForSpec(clientOpts.sensitiveHeaders, s)
	clientOpts.Headers = hdrs
	if s.Output.ResponseMediaType != "" {
		clientOpts.Accept = s.Output.ResponseMediaType
	}
	responseMediaType := mediatype.Parse(clientOpts.Accept)
	jsonResponse := !strings.Contains(responseMediaType, "*") && mediatype.HasJSONHint(responseMediaType)
	clientOpts.htmlResponseGuard = !s.Output.Binary && s.Output.Streaming == nil && (clientOpts.Accept == "" || jsonResponse)
	return path, body, clientOpts, nil
}

type queryPair struct {
	key string
	raw string
}

func sensitiveHeadersForSpec(base map[string]bool, s CommandSpec) map[string]bool {
	var out map[string]bool
	add := func(name string) {
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" {
			return
		}
		if out == nil {
			out = maps.Clone(base)
			if out == nil {
				out = map[string]bool{}
			}
		}
		out[name] = true
	}
	for _, p := range s.Params {
		if p.In == InHeader && (isSensitiveStringParam(p) || strings.EqualFold(p.Format, "password")) {
			add(p.Name)
		}
	}
	if s.Security != nil {
		for _, requirement := range s.Security.Requirements {
			for _, scheme := range requirement.Schemes {
				if scheme.Type == "apiKey" && scheme.In == "header" {
					add(scheme.Param)
				}
			}
		}
	}
	if out == nil {
		return base
	}
	return out
}

var queryDelimiters = map[string]string{
	"form":           ",",
	"spaceDelimited": "%20",
	"pipeDelimited":  "%7C",
}

var reservedQueryReplacer = strings.NewReplacer(
	"%3A", ":",
	"%2F", "/",
	"%3F", "?",
	"%5B", "[",
	"%5D", "]",
	"%40", "@",
	"%21", "!",
	"%24", "$",
	"%27", "'",
	"%28", "(",
	"%29", ")",
	"%2A", "*",
	"%2C", ",",
	"%3B", ";",
)

func pathParamValue(p ParamSpec, v any) (string, error) {
	if p.PathPattern != "" {
		return patternedPathParamValue(p, v)
	}

	if p.Style != "" && p.Style != "simple" && p.Style != "label" && p.Style != "matrix" {
		return "", fmt.Errorf("unsupported path style %q for parameter %q", p.Style, p.Name)
	}
	items := pathParamItems(v)
	if len(items) == 0 {
		return "", invalidPathParamFault(p)
	}
	escaped := make([]string, len(items))
	for i, item := range items {
		if item == "" || item == "." || item == ".." {
			return "", invalidPathParamFault(p)
		}
		escaped[i] = url.PathEscape(item)
	}
	switch p.Style {
	case "label":
		sep := ","
		if p.Explode {
			sep = "."
		}
		return "." + strings.Join(escaped, sep), nil
	case "matrix":
		prefix := ";" + url.PathEscape(p.Name) + "="
		if p.Explode {
			return prefix + strings.Join(escaped, prefix), nil
		}
		return prefix + strings.Join(escaped, ","), nil
	default:
		return strings.Join(escaped, ","), nil
	}
}

func pathParamItems(v any) []string {
	switch v.(type) {
	case []string, []int64, []float64, []bool:
		return operationStringValues(v)
	default:
		return []string{operationStringValue(v)}
	}
}

func invalidPathParamFault(p ParamSpec) error {
	target := "path parameter"
	if p.Flag != "" {
		target = "--" + p.Flag
	} else if p.Name != "" {
		target = p.Name
	}
	return NewUsageFault(nil, fmt.Sprintf("%s must not be empty or use . or .. path segments", target), "")
}

func cookieEscape(v string) string {
	return strings.ReplaceAll(url.QueryEscape(v), "+", "%20")
}

func reservedQueryEscape(v string) string {
	return reservedQueryReplacer.Replace(url.QueryEscape(v))
}

func queryEscape(p ParamSpec, value string) string {
	if p.AllowReserved {
		return reservedQueryEscape(value)
	}
	return url.QueryEscape(value)
}

func queryParamPairs(p ParamSpec, v any) ([]queryPair, error) {
	if p.Style != "" {
		if _, ok := queryDelimiters[p.Style]; !ok {
			return nil, fmt.Errorf("unsupported query style %q for parameter %q", p.Style, p.Name)
		}
	}
	switch v.(type) {
	case []string, []int64, []float64, []bool:
		return queryArrayPairs(p, operationStringValues(v)), nil
	case int64, float64, bool, string:
		return []queryPair{{key: p.Name, raw: queryEscape(p, operationStringValue(v))}}, nil
	default:
		return nil, fmt.Errorf("unsupported query value for parameter %q", p.Name)
	}
}

func queryArrayPairs(p ParamSpec, values []string) []queryPair {
	if len(values) == 0 {
		return nil
	}
	if p.Style == "" || p.Explode {
		out := make([]queryPair, len(values))
		for i, value := range values {
			out[i] = queryPair{key: p.Name, raw: queryEscape(p, value)}
		}
		return out
	}
	parts := make([]string, len(values))
	for i, value := range values {
		parts[i] = queryEscape(p, value)
	}
	return []queryPair{{key: p.Name, raw: strings.Join(parts, queryDelimiters[p.Style])}}
}

func encodeQueryPairs(pairs []queryPair) string {
	slices.SortStableFunc(pairs, func(a, b queryPair) int {
		return cmp.Compare(a.key, b.key)
	})
	var b strings.Builder
	for i, pair := range pairs {
		if i > 0 {
			b.WriteByte('&')
		}
		b.WriteString(url.QueryEscape(pair.key))
		b.WriteByte('=')
		b.WriteString(pair.raw)
	}
	return b.String()
}

func patternedPathParamValue(p ParamSpec, v any) (string, error) {
	invalid := func() (string, error) {
		return "", NewUsageFault(nil, fmt.Sprintf("--%s must match path pattern %s without empty, . or .. segments", p.Flag, p.PathPattern), "")
	}
	value, ok := v.(string)
	if !ok {
		return invalid()
	}
	var segments []string
	if value != "" {
		segments = strings.Split(value, "/")
	}
	for _, segment := range segments {
		if segment == "" || segment == "." || segment == ".." {
			return invalid()
		}
	}
	patterns := strings.Split(p.PathPattern, "/")
	n := 0
	for i, pattern := range patterns {
		if pattern == "**" {
			if i != len(patterns)-1 {
				return invalid()
			}
			n = len(segments)
			break
		}
		if pattern == "" || pattern == "." || pattern == ".." || strings.ContainsAny(pattern, "{}?:") || strings.Contains(pattern, "*") && pattern != "*" {
			return invalid()
		}
		if n >= len(segments) || pattern != "*" && pattern != segments[n] {
			return invalid()
		}
		n++
	}
	if n != len(segments) {
		return invalid()
	}
	escaped := make([]string, len(segments))
	for i, segment := range segments {
		escaped[i] = url.PathEscape(segment)
	}
	return strings.Join(escaped, "/"), nil
}
