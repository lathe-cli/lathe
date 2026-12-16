package openapi3

import (
	"fmt"
	"maps"
	"net/url"
	"os"
	"slices"
	"strings"

	"github.com/lathe-cli/lathe/internal/codegen/backends/document"
	"github.com/lathe-cli/lathe/internal/specsync"
)

type schemaDocuments struct {
	dir   string
	refs  map[string]string
	files []string
	roots map[string]*document.Node
}

func newSchemaDocuments(dir string, refs map[string]string) *schemaDocuments {
	return &schemaDocuments{
		dir:   dir,
		refs:  refs,
		files: slices.Compact(slices.Sorted(maps.Values(refs))),
		roots: map[string]*document.Node{},
	}
}

func (d *schemaDocuments) load(file string) (*document.Node, error) {
	if root := d.roots[file]; root != nil {
		return root, nil
	}
	path, err := specsync.RegularFilePath(d.dir, file)
	if err != nil {
		return nil, fmt.Errorf("invalid schema_refs cache file: %w", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read schema_refs cache file: %w", err)
	}
	root, diags := document.Read(path, data)
	if len(diags) != 0 {
		return nil, fmt.Errorf("invalid schema_refs document %q", file)
	}
	if root.Fields() == nil {
		return nil, fmt.Errorf("schema_refs document %q requires an object", file)
	}
	d.roots[file] = root
	return root, nil
}

type schemaTarget struct {
	file string
	name string
}

func (d *schemaDocuments) target(ref, file string) (schemaTarget, *document.Node, error) {
	base, fragment, _ := strings.Cut(ref, "#")
	if base != "" {
		file = d.refs[base]
	}
	if file == "" {
		return schemaTarget{}, nil, fmt.Errorf("unmapped schema reference: use a local component or declare the exact URL in openapi3.schema_refs")
	}
	target := schemaTarget{file: file}
	if fragment != "" {
		pointer, err := url.PathUnescape(fragment)
		name, ok := strings.CutPrefix(pointer, "/definitions/")
		if err != nil || !ok || name == "" || strings.Contains(name, "/") || strings.Contains(fragment, "#") {
			return schemaTarget{}, nil, fmt.Errorf("unsupported schema fragment: use the document root or #/definitions/<name>")
		}
		target.name, err = pointerName(name, "schemas")
		if err != nil {
			return schemaTarget{}, nil, err
		}
	}
	node, err := d.load(file)
	if err != nil {
		return schemaTarget{}, nil, err
	}
	if target.name != "" {
		node = node.Get("definitions", target.name)
	}
	if node.Fields() == nil {
		return schemaTarget{}, nil, fmt.Errorf("mapped schema reference has no valid object target")
	}
	return target, node, nil
}

func (r *referenceResolver) schemaTarget(ref, file string) (string, *document.Node, string, error) {
	if file == "" && strings.HasPrefix(ref, "#") {
		name, err := referenceName(ref, "schemas")
		if err != nil {
			return "", nil, "", err
		}
		node := r.root.Get("components", "schemas", name)
		if node.Fields() == nil {
			return "", nil, "", fmt.Errorf("schema reference has no valid object target")
		}
		return name, node, "", nil
	}
	target, node, err := r.documents.target(ref, file)
	if err != nil {
		return "", nil, "", err
	}
	if name, ok := r.names[target]; ok {
		return name, node, target.file, nil
	}
	index, _ := slices.BinarySearch(r.documents.files, target.file)
	suffix := "root"
	if target.name != "" {
		suffix = "def_" + target.name
	}
	base := fmt.Sprintf("external_%d_%s", index+1, suffix)
	name := base
	for i := 2; r.root.Get("components", "schemas", name) != nil || r.reachable[name] != nil; i++ {
		name = fmt.Sprintf("%s_%d", base, i)
	}
	r.names[target] = name
	return name, node, target.file, nil
}
