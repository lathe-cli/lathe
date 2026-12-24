package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

// ReadBody reads a request body from a file path. If path is "-", reads from stdin.
// It is equivalent to ReadBodyContext with a background context.
func ReadBody(path string) ([]byte, error) {
	return ReadBodyContext(context.Background(), path)
}

// ReadBodyContext reads a request body from a file path. If path is "-", it
// reads stdin until EOF or until ctx is done, whichever comes first, and
// returns ctx.Err() in the latter case.
func ReadBodyContext(ctx context.Context, path string) ([]byte, error) {
	if path == "-" {
		input := io.Reader(os.Stdin)
		if bound, ok := ctx.Value(bodyInputKey{}).(io.Reader); ok && bound != nil {
			input = bound
		}
		return readStdin(ctx, input)
	}
	return os.ReadFile(path)
}

// readStdin reads r until EOF unless ctx is done first, in which case it
// returns ctx.Err(). A read blocked on an open stdin cannot be interrupted, so
// the reading goroutine may outlive this call; that is acceptable because a
// canceled command is about to exit the process.
func readStdin(ctx context.Context, r io.Reader) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	type readResult struct {
		data []byte
		err  error
	}
	results := make(chan readResult, 1)
	go func() {
		data, err := io.ReadAll(r)
		results <- readResult{data: data, err: err}
	}()
	select {
	case res := <-results:
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return res.data, res.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type bodyInputKey struct{}

func WithBodyInput(ctx context.Context, input io.Reader) context.Context {
	return context.WithValue(ctx, bodyInputKey{}, input)
}

type bodyValue struct {
	path  string
	value any
	flag  string
}

func buildBodyFromSet(sets []string, stringSets []string, values ...bodyValue) ([]byte, error) {
	rootArray := false
	rootObject := false
	inspect := func(path string) error {
		segs, err := parsePath(path)
		if err != nil {
			return err
		}
		if len(segs) > 0 && segs[0].key == "" && segs[0].idx >= 0 {
			rootArray = true
		} else {
			rootObject = true
		}
		return nil
	}
	for _, kv := range sets {
		path, _, err := parseSet(kv, "--set")
		if err != nil {
			return nil, err
		}
		if err := inspect(path); err != nil {
			return nil, err
		}
	}
	for _, kv := range stringSets {
		path, _, err := parseSet(kv, "--set-str")
		if err != nil {
			return nil, err
		}
		if err := inspect(path); err != nil {
			return nil, err
		}
	}
	for _, field := range values {
		if err := inspect(field.path); err != nil {
			return nil, err
		}
	}
	if rootArray && rootObject {
		return nil, bodyUsageDetail("cannot combine top-level array index paths with object field paths")
	}
	out := map[string]any{}
	if err := mergeJSONBodySetsWithMode(out, "", nil, rootArray, sets, stringSets, values...); err != nil {
		return nil, err
	}
	if rootArray {
		return json.Marshal(out[""])
	}
	return json.Marshal(out)
}

func hasJSONBodyFlags(params []ParamSpec) bool {
	for _, param := range params {
		if param.In == InBody {
			return true
		}
	}
	return false
}

func jsonBodyFromFlags(s CommandSpec, input OperationInput) (map[string]any, []ParamSpec, error) {
	out := map[string]any{}
	var changed []ParamSpec
	for _, p := range s.Params {
		if p.In != InBody || !operationChanged(input, p) {
			continue
		}
		v, _, err := operationValue(input, p)
		if err != nil {
			return nil, nil, err
		}
		if p.NestedBody {
			if err := setNestedPath(out, p.Name, v); err != nil {
				return nil, nil, err
			}
		} else {
			out[p.Name] = v
		}
		changed = append(changed, p)
	}
	return out, changed, nil
}

func mergeJSONBodySets(out map[string]any, mergePath string, flagFields []ParamSpec, sets, stringSets []string, values ...bodyValue) error {
	return mergeJSONBodySetsWithMode(out, mergePath, flagFields, false, sets, stringSets, values...)
}

func mergeJSONBodySetsWithMode(out map[string]any, mergePath string, flagFields []ParamSpec, allowRootArray bool, sets, stringSets []string, values ...bodyValue) error {
	checkRootArray := func(path string) error {
		if allowRootArray {
			return nil
		}
		segs, err := parsePath(path)
		if err != nil {
			return err
		}
		if len(segs) > 0 && segs[0].key == "" && segs[0].idx >= 0 {
			return bodyUsageDetail("cannot combine top-level array index paths with object field paths")
		}
		return nil
	}
	allowMergedRootArray := allowRootArray && mergePath == ""
	for _, kv := range sets {
		path, value, err := parseSet(kv, "--set")
		if err != nil {
			return err
		}
		if err := checkRootArray(path); err != nil {
			return err
		}
		if err := rejectBodyFlagSetConflict(path, flagFields, "--set"); err != nil {
			return err
		}
		if err := setNestedPathWithMode(out, joinBodyPath(mergePath, path), inferValue(value), allowMergedRootArray); err != nil {
			return err
		}
	}
	for _, kv := range stringSets {
		path, value, err := parseSet(kv, "--set-str")
		if err != nil {
			return err
		}
		if err := checkRootArray(path); err != nil {
			return err
		}
		if err := rejectBodyFlagSetConflict(path, flagFields, "--set-str"); err != nil {
			return err
		}
		if err := setNestedPathWithMode(out, joinBodyPath(mergePath, path), value, allowMergedRootArray); err != nil {
			return err
		}
	}
	for _, field := range values {
		if err := checkRootArray(field.path); err != nil {
			return err
		}
		if err := rejectBodyFlagSetConflict(field.path, flagFields, field.flag); err != nil {
			return err
		}
		if err := setNestedPathWithMode(out, joinBodyPath(mergePath, field.path), field.value, allowMergedRootArray); err != nil {
			return err
		}
	}
	return nil
}

func rejectBodyFlagSetConflict(path string, flagFields []ParamSpec, setFlag string) error {
	for _, param := range flagFields {
		if param.In == InBody && !param.NestedBody && strings.ContainsAny(param.Name, ".[]") {
			continue
		}
		if !bodyPathContains(param.Name, path) && !bodyPathContains(path, param.Name) {
			continue
		}
		format := "body field %[4]q cannot be set by both --%[5]s and --%[2]s"
		if setFlag == "--set-str" {
			format = "body field %[4]q cannot be set by both --%[5]s and --%[3]s"
		}
		return bodyUsageDetail(format, param.Name, param.Flag)
	}
	return nil
}

func bodyPathContains(parent, child string) bool {
	return parent == child || strings.HasPrefix(child, parent+".") || strings.HasPrefix(child, parent+"[")
}

func buildEnvelopeBody(spec CommandSpec, template, mergePath string, vars map[string]any, varFlags []ParamSpec, sets, stringSets []string, fileData []byte, hasFile bool, values ...bodyValue) ([]byte, error) {
	if err := validateSensitiveBodySets(spec, sets, stringSets); err != nil {
		return nil, err
	}
	hasSets := len(sets) > 0 || len(stringSets) > 0 || len(values) > 0
	if hasFile && (hasSets || len(varFlags) > 0) {
		return nil, bodyUsageDetail("--%[1]s cannot be combined with --%[2]s, --%[3]s, or body flags")
	}
	decoded, err := decodeNumberPreserving([]byte(template))
	if err != nil {
		return nil, fmt.Errorf("invalid request body template: %w", err)
	}
	envelope, ok := decoded.(map[string]any)
	if !ok || envelope == nil {
		return nil, fmt.Errorf("request body template must be a JSON object")
	}
	if hasFile {
		if mergePath == "" {
			return nil, bodyUsageDetail("--%[1]s is not supported for this command's body template; use body flags, --%[2]s, or --%[3]s")
		}
		var v any
		if len(strings.TrimSpace(string(fileData))) > 0 {
			var err error
			v, err = decodeNumberPreserving(fileData)
			if err != nil {
				return nil, WithUsageDetail(fmt.Errorf("invalid --file JSON: %w", err), "request body must contain one valid JSON value")
			}
		}
		if err := setNestedPath(envelope, mergePath, v); err != nil {
			return nil, err
		}
	}
	for name, value := range vars {
		if err := setNestedPath(envelope, joinBodyPath(mergePath, name), value); err != nil {
			return nil, err
		}
	}
	if err := mergeJSONBodySets(envelope, mergePath, varFlags, sets, stringSets, values...); err != nil {
		return nil, err
	}
	return json.Marshal(envelope)
}

func joinBodyPath(prefix, path string) string {
	if prefix == "" {
		return path
	}
	return prefix + "." + path
}

func parseSet(kv string, flag string) (string, string, error) {
	eq := strings.Index(kv, "=")
	if eq < 0 {
		return "", "", bodySetSyntaxError(flag, "expects path=value; pass raw JSON with --%[1]s")
	}
	path := kv[:eq]
	if path == "" {
		return "", "", bodySetSyntaxError(flag, "requires a non-empty field path before '='")
	}
	return path, kv[eq+1:], nil
}

type pathSegment struct {
	key string
	idx int
}

func parsePath(path string) ([]pathSegment, error) {
	parts := strings.Split(path, ".")
	segs := make([]pathSegment, 0, len(parts))
	for _, p := range parts {
		if open := strings.Index(p, "["); open >= 0 && strings.HasSuffix(p, "]") {
			key := p[:open]
			index := p[open+1 : len(p)-1]
			if strings.HasPrefix(index, "-") {
				return nil, bodyUsageDetail("array index must be non-negative")
			}
			if idx, err := strconv.Atoi(index); err == nil {
				segs = append(segs, pathSegment{key: key, idx: idx})
				continue
			}
		}
		segs = append(segs, pathSegment{key: p, idx: -1})
	}
	return segs, nil
}

func setNestedPath(m map[string]any, path string, v any) error {
	return setNestedPathWithMode(m, path, v, false)
}

func setNestedPathWithMode(m map[string]any, path string, v any, allowRootArray bool) error {
	segs, err := parsePath(path)
	if err != nil {
		return err
	}
	return setNestedSegs(m, segs, v, allowRootArray)
}

func getNestedPath(v any, path string) (any, bool) {
	if path == "" {
		return v, true
	}
	segs, err := parsePath(path)
	if err != nil {
		return nil, false
	}
	return getNestedSegs(v, segs)
}

func getNestedSegs(v any, segs []pathSegment) (any, bool) {
	if len(segs) == 0 {
		return v, true
	}
	seg := segs[0]
	rest := segs[1:]
	m, ok := v.(map[string]any)
	if !ok {
		return nil, false
	}
	next, ok := m[seg.key]
	if !ok {
		return nil, false
	}
	if seg.idx >= 0 {
		arr, ok := next.([]any)
		if !ok || seg.idx >= len(arr) {
			return nil, false
		}
		next = arr[seg.idx]
	}
	return getNestedSegs(next, rest)
}

const maxBodyArrayIndex = 9999

func setNestedSegs(m map[string]any, segs []pathSegment, v any, allowRootArray bool) error {
	if len(segs) == 0 {
		return nil
	}
	seg := segs[0]
	rest := segs[1:]

	if seg.idx < 0 {
		if len(rest) == 0 {
			m[seg.key] = v
			return nil
		}
		switch next := m[seg.key].(type) {
		case map[string]any:
			return setNestedSegs(next, rest, v, false)
		case nil:
			child := map[string]any{}
			m[seg.key] = child
			return setNestedSegs(child, rest, v, false)
		default:
			return bodyPathConflictError()
		}
	}

	if seg.key == "" && !allowRootArray {
		return bodyUsageDetail("cannot combine top-level array index paths with object field paths")
	}

	if seg.idx > maxBodyArrayIndex {
		return bodyUsageDetail("array index exceeds maximum %[4]d", maxBodyArrayIndex)
	}

	var arr []any
	switch existing := m[seg.key].(type) {
	case []any:
		arr = existing
	case nil:
		arr = []any{}
	default:
		return bodyPathConflictError()
	}
	for len(arr) <= seg.idx {
		arr = append(arr, nil)
	}
	if len(rest) == 0 {
		arr[seg.idx] = v
	} else {
		var child map[string]any
		switch existing := arr[seg.idx].(type) {
		case map[string]any:
			child = existing
		case nil:
			child = map[string]any{}
		default:
			return bodyPathConflictError()
		}
		if err := setNestedSegs(child, rest, v, false); err != nil {
			return err
		}
		arr[seg.idx] = child
	}
	m[seg.key] = arr
	return nil
}

func inferValue(s string) any {
	switch s {
	case "true":
		return true
	case "false":
		return false
	case "null":
		return nil
	case "[]":
		return []any{}
	}
	if strings.Contains(s, "_") {
		return s
	}
	if value, err := decodeNumberPreserving([]byte(s)); err == nil {
		if number, ok := value.(json.Number); ok {
			return number
		}
	}
	return s
}

func bodyPathConflictError() error {
	return bodyUsageDetail("conflicting --%[2]s/--%[3]s paths: cannot combine a scalar value with nested fields or array elements on the same path")
}

func bodySetSyntaxError(flag, detail string) error {
	if flag == "--set-str" {
		return bodyUsageDetail("--%[3]s " + detail)
	}
	return bodyUsageDetail("--%[2]s " + detail)
}
