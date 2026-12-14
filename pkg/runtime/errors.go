package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"unicode"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"gopkg.in/yaml.v3"

	"github.com/lathe-cli/lathe/internal/diagnostic"
)

const (
	ExitOK               = 0
	ExitGeneral          = 1
	ExitUsage            = 2
	ExitAPIError         = 3
	ExitNotAuthenticated = 4
	ExitCanceled         = 130
)

const (
	CodeGeneral          = "general"
	CodeUsage            = "usage"
	CodeAPIError         = "api_error"
	CodeNotAuthenticated = "not_authenticated"
	CodeCanceled         = "canceled"
)

type ErrorHTTPContext struct {
	Status int `json:"status" yaml:"status"`
}

type LatheError struct {
	Code     string            `json:"code" yaml:"code"`
	Message  string            `json:"message" yaml:"message"`
	Detail   string            `json:"detail,omitempty" yaml:"detail,omitempty"`
	Hint     string            `json:"hint" yaml:"hint"`
	HTTP     *ErrorHTTPContext `json:"http,omitempty" yaml:"http,omitempty"`
	ExitCode int               `json:"-" yaml:"-"`
	cause    error
}

func (e *LatheError) Error() string {
	if e.cause != nil {
		return e.cause.Error()
	}
	return e.Message
}

func (e *LatheError) Unwrap() error {
	return e.cause
}

func NewLatheError(code string, exitCode int, cause error) *LatheError {
	return NewError(code, exitCode, cause.Error(), defaultErrorHint(code), cause)
}

func NewError(code string, exitCode int, message, hint string, cause error) *LatheError {
	return &LatheError{
		Code:     code,
		Message:  message,
		Hint:     hint,
		ExitCode: exitCode,
		cause:    cause,
	}
}

type UsageFault struct {
	Detail    string
	Hint      string
	cause     error
	flagParse bool
}

func (e *UsageFault) Error() string { return e.Detail }
func (e *UsageFault) Unwrap() error { return e.cause }

func NewUsageFault(cmd *cobra.Command, detail, hint string) *UsageFault {
	if hint == "" {
		hint = usageHint(cmd)
	}
	return &UsageFault{Detail: sanitizeErrorDetail(detail), Hint: sanitizeErrorDetail(hint)}
}

func usageHint(cmd *cobra.Command) string {
	if cmd == nil {
		return defaultErrorHint(CodeUsage)
	}
	return fmt.Sprintf("run `%s --help` and correct the arguments", diagnostic.Identifier(cmd.CommandPath()))
}

func InvalidOutputFormat(cmd *cobra.Command, formats ...string) *UsageFault {
	if len(formats) == 0 {
		formats = FormatterNames()
	}
	return NewUsageFault(cmd, "--output accepts: "+strings.Join(formats, ", "), "")
}

func InvalidHostname(cmd *cobra.Command) *UsageFault {
	return NewUsageFault(cmd, "--hostname requires a valid server host without credentials, a query, a fragment, or relative path segments", "")
}

func UnknownSubcommand(cmd *cobra.Command, token string) *UsageFault {
	names := []string{}
	nearest := ""
	distance := 3
	for _, child := range cmd.Commands() {
		if child.Hidden {
			continue
		}
		names = append(names, child.Name())
		for _, name := range append([]string{child.Name()}, child.Aliases...) {
			d := commandDistance(strings.ToLower(token), name)
			if d < distance {
				nearest, distance = child.Name(), d
			}
		}
	}
	sort.Strings(names)
	detail := fmt.Sprintf("subcommand not recognized under %s", diagnostic.Identifier(cmd.CommandPath()))
	if len(names) > 0 {
		detail += "; available subcommands: " + strings.Join(names, ", ")
	}
	hint := usageHint(cmd)
	if nearest != "" {
		hint = fmt.Sprintf("run `%s %s --help`", diagnostic.Identifier(cmd.CommandPath()), diagnostic.Identifier(nearest))
	}
	if cmd == cmd.Root() && token == "version" && findChildCommand(cmd, "version") == nil {
		hint = fmt.Sprintf("run `%s --version`", diagnostic.Identifier(cmd.Name()))
	}
	return NewUsageFault(cmd, detail, hint)
}

func commandDistance(a, b string) int {
	left, right := []rune(a), []rune(b)
	row := make([]int, len(right)+1)
	for j := range row {
		row[j] = j
	}
	for i, x := range left {
		prev := row[0]
		row[0] = i + 1
		for j, y := range right {
			old := row[j+1]
			cost := 0
			if x != y {
				cost = 1
			}
			row[j+1] = min(row[j+1]+1, row[j]+1, prev+cost)
			prev = old
		}
	}
	return row[len(right)]
}

func UsageSubcommands(cmd *cobra.Command, args []string) error {
	if len(args) > 0 {
		return UnknownSubcommand(cmd, args[0])
	}
	return nil
}

func FlagUsageFault(cmd *cobra.Command, cause error) error {
	detail := "flag not recognized under " + diagnostic.Identifier(cmd.CommandPath())
	text := cause.Error()
	flags := []string{}
	cmd.Flags().VisitAll(func(f *pflag.Flag) {
		if f.Hidden {
			return
		}
		flags = append(flags, "--"+f.Name)
		if strings.Contains(text, "for \"--"+f.Name+"\"") || strings.HasPrefix(text, "flag needs an argument: --"+f.Name) || f.Shorthand != "" && strings.HasPrefix(text, "flag needs an argument: '"+f.Shorthand+"' in -"+f.Shorthand) {
			detail = "--" + f.Name + " requires a value of type " + f.Value.Type()
		}
	})
	if strings.HasPrefix(detail, "flag not recognized") && len(flags) > 0 {
		detail += "; available flags: " + strings.Join(flags, ", ")
	}
	fault := NewUsageFault(cmd, detail, "")
	fault.cause = cause
	fault.flagParse = true
	return fault
}

type ErrorStage string

const (
	StagePreRequest      ErrorStage = "pre_request"
	StageRemoteSucceeded ErrorStage = "remote_succeeded"
	StageWorkflowStep    ErrorStage = "workflow_step"
	StageLocal           ErrorStage = "local"
)

type OperationalError struct {
	Code       string
	ExitCode   int
	Stage      ErrorStage
	SafeDetail string
	Hint       string
	StepID     string
	cause      error
}

func NewOperationalError(stage ErrorStage, detail, hint string, cause error) *OperationalError {
	code, exit := CodeGeneral, ExitGeneral
	if classified := ClassifyError(cause); classified != nil {
		code, exit = classified.Code, classified.ExitCode
	}
	return &OperationalError{Code: code, ExitCode: exit, Stage: stage, SafeDetail: sanitizeErrorDetail(detail), Hint: sanitizeErrorDetail(hint), cause: cause}
}
func (e *OperationalError) Error() string {
	if e.cause != nil {
		return e.cause.Error()
	}
	return e.SafeDetail
}
func (e *OperationalError) Unwrap() error { return e.cause }

func UsageError(cmd *cobra.Command, cause error) *LatheError {
	hint := "run the command with --help and correct the arguments"
	if cmd != nil && cmd.CommandPath() != "" {
		hint = fmt.Sprintf("run `%s --help` and correct the arguments", diagnostic.Identifier(cmd.CommandPath()))
	}
	le := NewError(CodeUsage, ExitUsage, "invalid command usage", sanitizeErrorDetail(hint), cause)
	le.Detail = "arguments do not match the declared command contract"
	var fault *UsageFault
	if errors.As(cause, &fault) {
		le.Detail, le.Hint = fault.Detail, fault.Hint
	}
	var de *usageDetailError
	if errors.As(cause, &de) {
		le.Detail = de.detail
	}
	return le
}

func bodyUsageError(cmd *cobra.Command, cause error, fileFlag, setFlag, stringSetFlag string) *LatheError {
	le := UsageError(cmd, cause)
	var original *LatheError
	if errors.As(cause, &original) && original.Code == CodeUsage {
		copy := *original
		le = &copy
		var de *usageDetailError
		if le.Detail == "" && errors.As(cause, &de) {
			le.Detail = de.detail
		}
	}
	if fileFlag == "" {
		fileFlag = "file"
	}
	if setFlag == "" {
		setFlag = "set"
	}
	if stringSetFlag == "" {
		stringSetFlag = "set-str"
	}
	fileFlag = diagnostic.Identifier(fileFlag)
	setFlag = diagnostic.Identifier(setFlag)
	stringSetFlag = diagnostic.Identifier(stringSetFlag)
	var schemaFailure *staticBodySchemaFailure
	if errors.As(cause, &schemaFailure) && cmd != nil {
		for _, commands := range cmd.Root().Commands() {
			if commands.Name() != "commands" {
				continue
			}
			for _, show := range commands.Commands() {
				if show.Name() == "show" {
					path := strings.TrimPrefix(cmd.CommandPath(), cmd.Root().CommandPath()+" ")
					includeHidden := ""
					if show.Flags().Lookup("include-hidden") != nil {
						for parent := cmd; parent != nil && parent != cmd.Root(); parent = parent.Parent() {
							if parent.Hidden {
								includeHidden = "--include-hidden "
								break
							}
						}
					}
					le.Hint = fmt.Sprintf("run `%s commands show %s%s --json` to inspect body.schema, then correct --%s, --%s, or --%s", diagnostic.Identifier(cmd.Root().Name()), includeHidden, diagnostic.Identifier(path), setFlag, stringSetFlag, fileFlag)
				}
			}
		}
	}
	var detail *bodyUsageDetailError
	if errors.As(cause, &detail) {
		le.Detail = sanitizeErrorDetail(detail.render(fileFlag, setFlag, stringSetFlag))
	}
	le.Hint = sanitizeErrorDetail(le.Hint)
	return le
}

type bodyUsageDetailError struct {
	format string
	args   []any
}

func (e *bodyUsageDetailError) render(fileFlag, setFlag, stringSetFlag string) string {
	if !strings.Contains(e.format, "%") && len(e.args) == 0 {
		return e.format
	}
	return fmt.Sprintf(e.format, append([]any{fileFlag, setFlag, stringSetFlag}, e.args...)...)
}

func (e *bodyUsageDetailError) Error() string {
	return e.render("file", "set", "set-str")
}

func bodyUsageDetail(format string, args ...any) error {
	err := &bodyUsageDetailError{format: format, args: args}
	return WithUsageDetail(err, err.Error())
}

const maxErrorDetailRunes = 240

type usageDetailError struct {
	cause  error
	detail string
}

func (e *usageDetailError) Error() string {
	return e.cause.Error()
}

func (e *usageDetailError) Unwrap() error {
	return e.cause
}

func WithUsageDetail(cause error, detail string) error {
	return &usageDetailError{cause: cause, detail: sanitizeErrorDetail(detail)}
}

func sanitizeErrorDetail(detail string) string {
	var b strings.Builder
	for _, r := range detail {
		if !unicode.IsGraphic(r) {
			r = ' '
		}
		b.WriteRune(r)
	}
	out := strings.Join(strings.Fields(b.String()), " ")
	runes := []rune(out)
	if len(runes) > maxErrorDetailRunes {
		out = strings.TrimSpace(string(runes[:maxErrorDetailRunes-1])) + "…"
	}
	return out
}

func UsageArgs(validate cobra.PositionalArgs) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if err := validate(cmd, args); err != nil {
			detail := "expected arguments: " + diagnostic.Identifier(cmd.Use)
			if len(strings.Fields(cmd.Use)) == 1 {
				detail = diagnostic.Identifier(cmd.CommandPath()) + " takes no positional arguments"
			}
			return NewUsageFault(cmd, detail, "")
		}
		return nil
	}
}

func newAPIError(cause error, status int) *LatheError {
	hint := "check the hostname, network connectivity, and TLS settings"
	if status != 0 {
		hint = "check the request and API documentation"
		switch {
		case status == 401 || status == 403:
			hint = "check authentication and authorization"
		case status == 429 || status >= 500:
			hint = "retry later or contact the API operator"
		}
	}
	err := NewError(CodeAPIError, ExitAPIError, "API request failed", hint, cause)
	if status != 0 {
		err.HTTP = &ErrorHTTPContext{Status: status}
	}
	var he *HTTPError
	if errors.As(cause, &he) {
		err.Detail = declaredServerMessage(he)
	}
	return err
}

const maxServerErrorBodyBytes = 32 << 10

func declaredServerMessage(he *HTTPError) string {
	if he == nil || len(he.Body) == 0 || len(he.Body) > maxServerErrorBodyBytes {
		return ""
	}
	if !isJSONErrorMediaType(he.ContentType) {
		return ""
	}
	redact := func(detail string) string {
		if he.redactCredential != nil {
			detail = he.redactCredential(detail)
		}
		return sanitizeErrorDetail(detail)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(he.Body, &doc); err != nil {
		return ""
	}
	if s := jsonStringField(doc["message"]); s != "" {
		return redact(s)
	}
	if raw, ok := doc["error"]; ok {
		if s := jsonStringField(raw); s != "" {
			return redact(s)
		}
		var nested map[string]json.RawMessage
		if err := json.Unmarshal(raw, &nested); err == nil {
			if s := jsonStringField(nested["message"]); s != "" {
				return redact(s)
			}
		}
	}
	if s := jsonStringField(doc["detail"]); s != "" {
		return redact(s)
	}
	return ""
}

func isJSONErrorMediaType(contentType string) bool {
	mt, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(contentType)), ";")
	mt = strings.TrimSpace(mt)
	return mt == "application/json" || strings.HasSuffix(mt, "+json")
}

func jsonStringField(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return ""
	}
	return strings.TrimSpace(s)
}

func ClassifyError(err error) *LatheError {
	if err == nil {
		return nil
	}

	var op *OperationalError
	if errors.As(err, &op) {
		code, exit := op.Code, op.ExitCode
		if code == "" {
			code = CodeGeneral
		}
		if exit == 0 {
			exit = ExitGeneral
		}
		le := NewError(code, exit, "command failed", op.Hint, err)
		le.Detail = sanitizeErrorDetail(op.SafeDetail)
		var he *HTTPError
		if errors.As(op.cause, &he) {
			le.HTTP = &ErrorHTTPContext{Status: he.Status}
		}
		if op.Stage == StageRemoteSucceeded {
			le.Detail = sanitizeErrorDetail("the remote operation already succeeded; " + op.SafeDetail)
			le.Hint = "do not repeat the request; inspect the remote result and repair local output or configuration"
		}
		if op.Stage == StageWorkflowStep && op.StepID != "" {
			le.Detail = sanitizeErrorDetail("workflow step " + diagnostic.Identifier(op.StepID) + ": " + op.SafeDetail)
		}
		if le.Hint == "" {
			le.Hint = "inspect local configuration and permissions"
		}
		return le
	}
	if errors.Is(err, context.Canceled) {
		return NewError(CodeCanceled, ExitCanceled, "command canceled", "retry the command when ready", err)
	}
	var fault *UsageFault
	if errors.As(err, &fault) {
		return UsageError(nil, fault)
	}

	var le *LatheError
	if errors.As(err, &le) {
		if le.Hint == "" {
			le.Hint = defaultErrorHint(le.Code)
		}
		return le
	}
	if errors.Is(err, ErrNotAuthenticated) {
		return NewError(CodeNotAuthenticated, ExitNotAuthenticated, "authentication required", "run `auth login` for the selected hostname", err)
	}
	var he *HTTPError
	if errors.As(err, &he) {
		return newAPIError(err, he.Status)
	}
	return NewError(CodeGeneral, ExitGeneral, "command failed", "check local configuration and retry", err)
}

func defaultErrorHint(code string) string {
	switch code {
	case CodeUsage:
		return "run the command with --help and correct the arguments"
	case CodeAPIError:
		return "check the request and API documentation"
	case CodeNotAuthenticated:
		return "run `auth login` for the selected hostname"
	case CodeCanceled:
		return "retry the command when ready"
	default:
		return "check local configuration and retry"
	}
}

type errorEnvelope struct {
	Error LatheError `json:"error" yaml:"error"`
}

type silentExitError interface {
	SilentExitCode() int
}

func FormatError(err error, format string, w io.Writer) int {
	le := ClassifyError(err)
	if le == nil {
		return ExitOK
	}
	switch NormalizeOutputFormat(format) {
	case "json":
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(errorEnvelope{Error: *le})
	case "yaml":
		enc := yaml.NewEncoder(w)
		enc.SetIndent(2)
		_ = enc.Encode(errorEnvelope{Error: *le})
		_ = enc.Close()
	default:
		fmt.Fprintln(w, "Error:", le.Message)
		if le.Detail != "" {
			fmt.Fprintln(w, "Detail:", le.Detail)
		}
		fmt.Fprintln(w, "Hint:", le.Hint)
	}
	return le.ExitCode
}

func Execute(cmd *cobra.Command) int {
	return ExecuteArgs(cmd, nil)
}

func ExecuteArgs(cmd *cobra.Command, args []string) int {
	cmd.SilenceErrors = true
	matched, err := cmd.ExecuteC()
	if err == nil {
		return ExitOK
	}
	var silent silentExitError
	if errors.As(err, &silent) {
		return silent.SilentExitCode()
	}
	if matched == nil {
		matched = cmd
	}
	var outputError interface{ ErrorOutputFormat() string }
	if errors.As(err, &outputError) {
		return FormatError(err, outputError.ErrorOutputFormat(), cmd.ErrOrStderr())
	}
	var fault *UsageFault
	if ((errors.As(err, &fault) && fault.flagParse) || matched.DisableFlagParsing) && len(args) > 0 {
		return FormatError(err, errorOutputFormatForCommand(matched, args), cmd.ErrOrStderr())
	}
	format, _ := OutputMode(matched, true)
	if format == "" {
		format = defaultCommandOutput(matched)
	}
	return FormatError(err, format, cmd.ErrOrStderr())
}
