package openapi3

import (
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"

	"github.com/lathe-cli/lathe/internal/codegen/backends/document"
	"github.com/lathe-cli/lathe/internal/diagnostic"
)

type referenceResolver struct {
	root      *document.Node
	diags     diagnostic.Collection
	documents *schemaDocuments
	names     map[schemaTarget]string
	reachable map[string]*document.Node
}

func referenceName(ref, kind string) (string, error) {
	u, err := url.Parse(ref)
	if err != nil || !strings.HasPrefix(ref, "#") {
		return "", fmt.Errorf("unsupported %s reference: use a local #/components/%s/... reference", kind, kind)
	}
	parts := strings.Split(u.Fragment, "/")
	if len(parts) != 4 || parts[0] != "" || parts[1] != "components" || parts[2] != kind || parts[3] == "" {
		return "", fmt.Errorf("unsupported %s reference: use a local #/components/%s/... reference", kind, kind)
	}
	return pointerName(parts[3], kind)
}

func pointerName(name, kind string) (string, error) {
	for i := 0; i < len(name); i++ {
		if name[i] == '~' {
			if i+1 == len(name) || name[i+1] != '0' && name[i+1] != '1' {
				return "", fmt.Errorf("invalid JSON pointer in %s reference", kind)
			}
			i++
		}
	}
	return strings.NewReplacer("~1", "/", "~0", "~").Replace(name), nil
}

func (r *referenceResolver) resolve(n *document.Node, kind string) (*document.Node, diagnostic.Collection) {
	var diags diagnostic.Collection
	var layers []*document.Node
	seen := map[string]bool{}
	for !n.Get("$ref").Null() {
		layers = append(layers, n)
		ref := n.Get("$ref")
		name, err := referenceName(ref.Text(), kind)
		if _, ok := ref.Value.(string); !ok {
			err = fmt.Errorf("%s reference must be a string", kind)
		}
		if err != nil {
			diags.Add(ref.Position, "%v", err)
			break
		}
		if seen[name] {
			diags.Add(ref.Position, "cyclic %s reference %q", kind, ref.Text())
			break
		}
		seen[name] = true
		target := r.root.Get("components", kind, name)
		if target.Null() || target.Fields() == nil {
			diags.Add(ref.Position, "%s reference %q has no valid object target", kind, ref.Text())
			break
		}
		n = target
	}
	if n.Fields() == nil {
		if !n.Null() {
			diags.Add(n.Position, "%s requires an object", kind)
		}
		return n, diags
	}
	fields := maps.Clone(n.Fields())
	delete(fields, "$ref")
	for i := len(layers) - 1; i >= 0; i-- {
		for key, value := range layers[i].Fields() {
			if key != "$ref" && !value.Null() && (kind == "pathItems" || key == "description" || key == "summary" && kind != "requestBodies") {
				fields[key] = value
			}
		}
	}
	out := n.WithFields(fields)
	if len(layers) > 0 {
		diags = append(diags, validateObject(out, kind)...)
	}
	return out, diags
}

func validateObject(n *document.Node, kind string) diagnostic.Collection {
	var allowed []string
	switch kind {
	case "pathItems":
		allowed = []string{"summary", "description", "parameters", "servers", "get", "post", "put", "delete", "patch", "head", "options", "trace", "query", "additionalOperations"}
	case "requestBodies":
		allowed = []string{"description", "required", "content"}
	case "responses":
		allowed = []string{"description", "summary", "headers", "content", "links"}
	default:
		return nil
	}
	var diags diagnostic.Collection
	for _, key := range slices.Sorted(maps.Keys(n.Fields())) {
		if !strings.HasPrefix(key, "x-") && !slices.Contains(allowed, key) {
			diags.Add(n.Get(key).Position, "invalid field %q in %s object", key, kind)
		}
	}
	return diags
}

func (r *referenceResolver) parameters(n *document.Node) *document.Node {
	if n.Null() || n.Items() == nil {
		return n
	}
	items := make([]*document.Node, len(n.Items()))
	for i, param := range n.Items() {
		if param.Null() {
			position := n.Position
			if param != nil {
				position = param.Position
			}
			r.diags.Add(position, "parameter requires an object")
			continue
		}
		resolved, diags := r.resolve(param, "parameters")
		r.diags = append(r.diags, diags...)
		if len(diags) > 0 {
			continue
		}
		if resolved.Fields() != nil {
			if resolved.Get("name").Text() == "" {
				r.diags.Add(resolved.Position, "parameter requires a name")
			}
			location := resolved.Get("in")
			if !slices.Contains([]string{"header", "query", "path", "cookie"}, location.Text()) {
				position := resolved.Position
				if location != nil {
					position = location.Position
				}
				r.diags.Add(position, "parameter requires a header, query, path, or cookie location")
			}
			if schema := resolved.Get("schema"); schema != nil {
				resolved.Fields()["schema"] = r.schema(schema, "", nil)
			}
		}
		items[i] = resolved
	}
	return &document.Node{Position: n.Position, Value: items}
}

func (r *referenceResolver) content(n *document.Node) {
	content := n.Get("content")
	if content.Fields() == nil {
		return
	}
	media := maps.Clone(content.Fields())
	for _, name := range slices.Sorted(maps.Keys(media)) {
		item := media[name]
		if schema := item.Get("schema"); schema != nil {
			fields := maps.Clone(item.Fields())
			fields["schema"] = r.schema(schema, "", nil)
			media[name] = item.WithFields(fields)
		}
	}
	n.Fields()["content"] = content.WithFields(media)
}
