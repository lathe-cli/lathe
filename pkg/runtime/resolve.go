package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
)

type Lookup struct {
	OperationID string `json:"operation_id"`
	QueryParam  string `json:"query_param,omitempty"`
	ListPath    string `json:"list_path,omitempty"`
	MatchField  string `json:"match_field"`
	ValueField  string `json:"value_field"`
}

type ResolutionSpec struct {
	Lookup
	Operation CommandSpec
}

func (r ResolutionSpec) Validate(target CommandSpec, param ParamSpec) error {
	source := r.Operation
	if (param.In != InPath && param.In != InQuery) || param.GoType != "string" || param.PathPattern != "" || len(param.Enum) > 0 || isSensitiveStringParam(param) {
		return fmt.Errorf("resolve requires a non-sensitive string path or query parameter without an enum or path pattern")
	}
	if r.OperationID == "" || source.OperationID != r.OperationID || source.OperationID == target.OperationID {
		return fmt.Errorf("resolve must reference a different operation by ID")
	}
	if source.Hidden || source.Method != "GET" || catalogMutation(source) != MutationRead || source.RequestBody != nil ||
		source.Output.Streaming != nil || source.Output.Binary || source.Output.Pagination != nil || !supportsJSONBodyBuilder(source.Output.ResponseMediaType) {
		return fmt.Errorf("resolve requires a visible, unpaginated JSON GET operation without a request body")
	}
	if source.DefaultHostname != target.DefaultHostname || (source.Security == nil || !source.Security.Public) && !reflect.DeepEqual(source.Security, target.Security) {
		return fmt.Errorf("resolve requires the same hostname and a public operation or identical authentication")
	}
	if strings.TrimSpace(r.MatchField) == "" || strings.TrimSpace(r.ValueField) == "" {
		return fmt.Errorf("resolve requires match_field and value_field")
	}
	if _, err := parsePath(r.ListPath); err != nil {
		return err
	}
	query := -1
	if r.QueryParam != "" {
		var ok bool
		query, ok = runtimeParamIndex(source.Params, r.QueryParam)
		if !ok {
			return fmt.Errorf("resolve query_param must identify one parameter")
		}
	}
	for i, p := range source.Params {
		if p.Resolve != nil || p.In == InFormData || p.In == InBody || p.In == InVariable {
			return fmt.Errorf("resolve does not support chained lookups or body parameters")
		}
		if i == query {
			if p.In != InQuery || p.GoType != "string" || isSensitiveStringParam(p) || len(p.Enum) > 0 {
				return fmt.Errorf("resolve query_param must be a non-sensitive string query parameter without an enum")
			}
		} else if p.Required && p.Default == "" {
			return fmt.Errorf("resolve cannot supply required parameter %q", p.Name)
		}
	}
	return nil
}

func resolveNames(ctx context.Context, s CommandSpec, input OperationInput, opts OperationOptions) (bool, error) {
	changed := false
	for _, p := range s.Params {
		if p.Resolve == nil || !operationChanged(input, p) {
			continue
		}
		v, _, err := operationValue(input, p)
		if err != nil {
			return false, err
		}
		name, lookup := strings.CutPrefix(operationStringValue(v), "name:")
		if !lookup {
			continue
		}
		if strings.TrimSpace(name) == "" {
			return false, NewError(CodeUsage, ExitUsage, "missing lookup name", "supply a name after name:", nil)
		}
		if err := p.Resolve.Validate(s, p); err != nil {
			return false, err
		}
		data, err := p.Resolve.fetchCandidates(ctx, name, opts)
		if err != nil {
			classified := ClassifyError(err)
			failure := NewError(classified.Code, classified.ExitCode, fmt.Sprintf("lookup for --%s failed", p.Flag), classified.Hint, nil)
			failure.HTTP = classified.HTTP
			return false, failure
		}
		id, err := p.Resolve.matchID(data, name)
		if err != nil {
			return false, NewError(CodeUsage, ExitUsage, fmt.Sprintf("resolve --%s: %s", p.Flag, err), "supply the ID directly", err)
		}
		input.Values[p.Key()] = id
		changed = true
	}
	return changed, nil
}

func (r ResolutionSpec) fetchCandidates(ctx context.Context, name string, opts OperationOptions) ([]byte, error) {
	source := r.Operation
	source.SetContext = nil
	input := OperationInput{Values: map[string]any{}}
	if r.QueryParam != "" {
		input.Values[r.QueryParam] = name
	}
	result, err := InvokeOperation(ctx, source, input, OperationOptions{Hostname: opts.Hostname, HostSource: opts.HostSource, Client: opts.Client})
	return result.Data, err
}

func (r ResolutionSpec) matchID(data []byte, name string) (string, error) {
	doc, err := decodeNumberPreserving(data)
	if err != nil {
		return "", fmt.Errorf("lookup returned invalid JSON")
	}
	list, _ := getNestedPath(doc, r.ListPath)
	rows, ok := list.([]any)
	if !ok {
		return "", fmt.Errorf("lookup result must be an array")
	}
	var id string
	for _, row := range rows {
		obj, _ := row.(map[string]any)
		match, ok := obj[r.MatchField].(string)
		if !ok {
			return "", fmt.Errorf("lookup returned an invalid match field")
		}
		if match != name {
			continue
		}
		if id != "" {
			return "", fmt.Errorf("ambiguous name")
		}
		switch value := obj[r.ValueField].(type) {
		case string:
			id = value
		case json.Number:
			if !strings.ContainsAny(value.String(), ".eE") {
				id = value.String()
			}
		}
		if strings.TrimSpace(id) == "" || id == "." || id == ".." || strings.ContainsAny(id, "/\\") {
			return "", fmt.Errorf("lookup returned an invalid ID")
		}
	}
	if id == "" {
		return "", fmt.Errorf("name not found")
	}
	return id, nil
}
