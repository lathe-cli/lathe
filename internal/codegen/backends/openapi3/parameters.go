package openapi3

import (
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
)

func resolveDocumentParameters(doc *oas3Doc) error {
	for _, path := range slices.Sorted(maps.Keys(doc.Paths)) {
		item := doc.Paths[path]
		inherited := false
		for _, pair := range item.operations() {
			if pair.op == nil || !pair.op.exposed {
				continue
			}
			var err error
			if !inherited {
				item.Parameters, err = resolveParameters(item.Parameters, doc.Components)
				if err != nil {
					return fmt.Errorf("path %s parameters: %w", path, err)
				}
				inherited = true
			}
			pair.op.Parameters, err = resolveParameters(pair.op.Parameters, doc.Components)
			if err != nil {
				return fmt.Errorf("%s %s (%s) parameters: %w", pair.method, path, pair.op.OperationID, err)
			}
		}
	}
	return nil
}

func resolveParameters(params []parameter, components *components) ([]parameter, error) {
	for i, p := range params {
		resolved, err := resolveParameter(p, components)
		if err != nil {
			return nil, fmt.Errorf("entry %d: %w", i, err)
		}
		params[i] = resolved
	}
	return params, nil
}

func resolveParameter(p parameter, components *components) (parameter, error) {
	seen := map[string]bool{}
	var description *string
	for p.Ref != "" {
		ref := p.Ref
		if seen[ref] {
			return parameter{}, fmt.Errorf("cyclic parameter reference %q", ref)
		}
		seen[ref] = true
		if description == nil {
			description = p.Description
		}
		name, err := parameterReferenceName(ref)
		if err != nil {
			return parameter{}, err
		}
		if components == nil || components.Parameters[name] == nil {
			return parameter{}, fmt.Errorf("parameter reference %q has no parameter target", ref)
		}
		p = *components.Parameters[name]
	}
	if p.Name == "" || !slices.Contains([]string{"header", "query", "path", "cookie"}, p.In) {
		return parameter{}, fmt.Errorf("parameter requires a name and a header, query, path, or cookie location")
	}
	if description != nil {
		p.Description = description
	}
	return p, nil
}

func parameterReferenceName(ref string) (string, error) {
	u, err := url.Parse(ref)
	if err != nil || !strings.HasPrefix(ref, "#") {
		return "", fmt.Errorf("unsupported parameter reference %q: use a local #/components/parameters/... reference", ref)
	}
	parts := strings.Split(u.Fragment, "/")
	if len(parts) != 4 || parts[0] != "" || parts[1] != "components" || parts[2] != "parameters" || parts[3] == "" {
		return "", fmt.Errorf("unsupported parameter reference %q: use a local #/components/parameters/... reference", ref)
	}
	name := parts[3]
	for i := 0; i < len(name); i++ {
		if name[i] == '~' {
			if i+1 == len(name) || name[i+1] != '0' && name[i+1] != '1' {
				return "", fmt.Errorf("invalid JSON pointer in parameter reference %q", ref)
			}
			i++
		}
	}
	return strings.NewReplacer("~1", "/", "~0", "~").Replace(name), nil
}
