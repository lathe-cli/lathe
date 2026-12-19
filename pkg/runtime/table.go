package runtime

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/rivo/uniseg"
)

var preferredColumns = []string{
	"metadata.name", "name",
	"metadata.namespace", "namespace",
	"status.phase", "phase",
	"status", "state",
	"status.ready",
	"kind", "type",
	"spec.provider", "spec.region",
	"status.version", "spec.version",
	"metadata.creationTimestamp", "creationTimestamp",
	"id", "uid", "uuid", "modelName",
}

func PreferredColumns() []string {
	return slices.Clone(preferredColumns)
}

const maxColumns = 6

func renderTable(data []byte, w io.Writer, hints OutputHints) error {
	v, err := decodeNumberPreserving(data)
	if err != nil {
		_, werr := io.WriteString(w, sanitizeCell(string(data)))
		return werr
	}
	rows := extractRowsWithResultPath(v, hints.ListPath, hints.ResultPath)
	if len(rows) == 0 {
		if emptyList(data, hints.ListPath) {
			if len(hints.DefaultColumns) > 0 {
				return writeTable(hints.DefaultColumns, nil, hints, w)
			}
			return nil
		}
		return renderTableJSON(data, w)
	}
	cols := chooseColumns(rows, hints)
	if len(cols) == 0 {
		return renderTableJSON(data, w)
	}
	return writeTable(cols, rows, hints, w)
}

func renderTableJSON(data []byte, w io.Writer) error {
	var encoded bytes.Buffer
	if err := renderStructured(data, &encoded, writeIndentedJSON); err != nil {
		return err
	}
	var safe strings.Builder
	for _, r := range encoded.String() {
		if r != '\n' && terminalControlRune(r) {
			fmt.Fprintf(&safe, "\\u%04x", r)
		} else {
			safe.WriteRune(r)
		}
	}
	_, err := io.WriteString(w, safe.String())
	return err
}

func chooseColumns(rows []map[string]any, hints OutputHints) []string {
	if len(hints.DefaultColumns) == 0 {
		return pickColumns(rows)
	}
	var picked []string
	for _, c := range hints.DefaultColumns {
		for _, r := range rows {
			if _, ok := tableValue(r, c, hints.ColumnFormats[c], true); ok {
				picked = append(picked, c)
				break
			}
		}
	}
	if len(picked) == 0 {
		return pickColumns(rows)
	}
	return picked
}

func extractRowsWithResultPath(v any, listPath, resultPath string) []map[string]any {
	switch m := v.(type) {
	case map[string]any:
		if listPath != "" {
			if raw, ok := getNestedPath(m, listPath); ok {
				arr, ok := raw.([]any)
				if !ok {
					return nil
				}
				return itemsToRows(arr)
			}
			return nil
		}
		if resultPath != "" {
			if raw, ok := getNestedPath(m, resultPath); ok {
				if obj, ok := raw.(map[string]any); ok {
					return []map[string]any{obj}
				}
				return nil
			}
			return nil
		}
		if items, ok := m["items"].([]any); ok {
			return itemsToRows(items)
		}
		return []map[string]any{m}
	case []any:
		return itemsToRows(m)
	}
	return nil
}

func itemsToRows(items []any) []map[string]any {
	out := make([]map[string]any, 0, len(items))
	for _, it := range items {
		if m, ok := it.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func pickColumns(rows []map[string]any) []string {
	pathSet := map[string]struct{}{}
	for _, r := range rows {
		collectPaths(r, "", 2, pathSet)
	}
	if len(pathSet) == 0 {
		return nil
	}

	used := map[string]struct{}{}
	picked := []string{}

	for _, p := range preferredColumns {
		if _, ok := pathSet[p]; !ok {
			continue
		}
		if _, seen := used[p]; seen {
			continue
		}
		picked = append(picked, p)
		used[p] = struct{}{}
		if len(picked) >= maxColumns {
			return picked
		}
	}

	var rest1, rest2 []string
	for p := range pathSet {
		if _, ok := used[p]; ok {
			continue
		}
		if strings.Contains(p, ".") {
			rest2 = append(rest2, p)
		} else {
			rest1 = append(rest1, p)
		}
	}
	sort.Strings(rest1)
	sort.Strings(rest2)
	picked = append(picked, rest1...)
	picked = append(picked, rest2...)
	if len(picked) > maxColumns {
		picked = picked[:maxColumns]
	}
	return picked
}

// collectPaths walks v up to maxDepth and records every scalar leaf as a dot path.
// Arrays and nulls are skipped (they don't render well as a table column).
func collectPaths(v any, prefix string, maxDepth int, out map[string]struct{}) {
	m, ok := v.(map[string]any)
	if !ok {
		return
	}
	for k, vv := range m {
		key := k
		if prefix != "" {
			key = prefix + "." + k
		}
		switch vv.(type) {
		case map[string]any:
			if strings.Count(key, ".")+1 < maxDepth {
				collectPaths(vv, key, maxDepth, out)
			}
		case []any, nil:
			// skip
		default:
			out[key] = struct{}{}
		}
	}
}

func lookupPath(row map[string]any, path string, formats map[string]ColumnFormat, explicit bool) string {
	v, ok := tableValue(row, path, formats[path], explicit)
	if !ok {
		return ""
	}
	if format, ok := formats[path]; ok {
		if formatted, ok := formatColumnValue(v, format); ok {
			return formatted
		}
	}
	return stringify(v)
}

func tableValue(row map[string]any, path string, format ColumnFormat, allowScalarArray bool) (any, bool) {
	v, ok := getNestedPath(row, path)
	if !ok {
		return nil, false
	}
	if format.Kind == "count" {
		items, ok := v.([]any)
		if !ok {
			return nil, false
		}
		return len(items), true
	}
	if v == nil {
		return nil, false
	}
	switch arr := v.(type) {
	case map[string]any:
		return nil, false
	case []any:
		if !allowScalarArray || len(arr) == 0 {
			return nil, false
		}
		parts := make([]string, 0, len(arr))
		for _, item := range arr {
			if item == nil {
				return nil, false
			}
			switch item.(type) {
			case map[string]any, []any:
				return nil, false
			default:
				parts = append(parts, stringify(item))
			}
		}
		return strings.Join(parts, ", "), true
	default:
		return v, true
	}
}

func stringify(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case nil:
		return ""
	case json.Number:
		return x.String()
	case float64:
		if x == float64(int64(x)) {
			return fmt.Sprintf("%d", int64(x))
		}
		return fmt.Sprintf("%v", x)
	case bool:
		return fmt.Sprintf("%v", x)
	default:
		return fmt.Sprintf("%v", x)
	}
}

func writeTable(cols []string, rows []map[string]any, hints OutputHints, w io.Writer) error {
	type cell struct {
		text  string
		width int
	}
	alignments := make([]string, len(cols))
	for i, path := range cols {
		alignments[i] = columnAlignment(path, hints.ColumnAlignments, hints.ColumnFormats)
	}
	header := make([]cell, len(cols))
	cells := make([][]cell, len(rows))
	widths := make([]int, len(cols))
	for col, path := range cols {
		text := sanitizeCell(columnHeader(path, hints.ColumnLabels))
		width := uniseg.StringWidth(text)
		header[col] = cell{text: text, width: width}
		widths[col] = max(widths[col], width)
	}
	explicitCols := len(hints.DefaultColumns) > 0
	for row := range rows {
		rowCells := make([]cell, len(cols))
		for col, path := range cols {
			text := sanitizeCell(lookupPath(rows[row], path, hints.ColumnFormats, explicitCols))
			width := uniseg.StringWidth(text)
			rowCells[col] = cell{text: text, width: width}
			widths[col] = max(widths[col], width)
		}
		cells[row] = rowCells
	}
	var output strings.Builder
	appendRow := func(rowCells []cell) {
		for col := range cols {
			value := rowCells[col]
			pad := widths[col] - value.width
			if alignments[col] == "right" {
				output.WriteString(strings.Repeat(" ", pad))
				output.WriteString(value.text)
			} else {
				output.WriteString(value.text)
				if col < len(cols)-1 {
					output.WriteString(strings.Repeat(" ", pad))
				}
			}
			if col < len(cols)-1 {
				output.WriteString("  ")
			}
		}
		output.WriteByte('\n')
	}
	appendRow(header)
	for _, rowCells := range cells {
		appendRow(rowCells)
	}
	_, err := io.WriteString(w, output.String())
	return err
}

func columnAlignment(path string, alignments map[string]string, formats map[string]ColumnFormat) string {
	switch alignments[path] {
	case "left", "right":
		return alignments[path]
	}
	if format, ok := formats[path]; ok {
		if resolved, valid := resolveColumnFormat(format); valid {
			format = resolved
		}
		switch format.Kind {
		case "currency", "count", "number", "scaled_number":
			return "right"
		}
	}
	return "left"
}

func columnHeader(path string, labels map[string]string) string {
	if label := labels[path]; label != "" {
		return label
	}
	if i := strings.LastIndexByte(path, '.'); i >= 0 {
		return strings.ToUpper(path[i+1:])
	}
	return strings.ToUpper(path)
}

func emptyList(data []byte, path string) bool {
	v, err := decodeNumberPreserving(data)
	if err != nil {
		return false
	}
	if m, ok := v.(map[string]any); ok {
		if path != "" {
			v, _ = getNestedPath(m, path)
		} else {
			v = m["items"]
		}
	}
	items, ok := v.([]any)
	return ok && len(items) == 0
}

func sanitizeCell(value string) string {
	var out strings.Builder
	runes := []rune(value)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if r == '\x1b' || r == '\u009b' || r == '\u009d' {
			kind := r
			if r == '\x1b' {
				i++
				if i >= len(runes) {
					break
				}
				kind = runes[i]
			}
			if kind == '[' || kind == '\u009b' {
				for i++; i < len(runes); i++ {
					if runes[i] >= 0x40 && runes[i] <= 0x7e {
						break
					}
				}
			} else if kind == ']' || kind == '\u009d' {
				for i++; i < len(runes); i++ {
					if runes[i] == '\a' || runes[i] == '\u009c' {
						break
					}
					if runes[i] == '\x1b' && i+1 < len(runes) && runes[i+1] == '\\' {
						i++
						break
					}
				}
			}
			continue
		}
		if r == '\r' || r == '\n' || r == '\t' {
			out.WriteByte(' ')
			continue
		}
		if terminalControlRune(r) {
			continue
		}
		out.WriteRune(r)
	}
	return out.String()
}

func terminalControlRune(r rune) bool {
	return unicode.IsControl(r) || r == 0x061c || r == 0x200e || r == 0x200f || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069
}
