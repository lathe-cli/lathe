package document

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"unicode/utf8"

	"github.com/lathe-cli/lathe/internal/diagnostic"
)

type jsonReader struct {
	decoder *json.Decoder
	data    []byte
	lines   []int
	file    string
	diags   diagnostic.Collection
}

func readJSON(path string, data []byte) (*Node, diagnostic.Collection) {
	r := &jsonReader{data: data, file: path, lines: []int{0}}
	for i, b := range data {
		if b == '\n' {
			r.lines = append(r.lines, i+1)
		}
	}
	if !json.Valid(data) {
		var raw json.RawMessage
		err := json.Unmarshal(data, &raw)
		var syntax *json.SyntaxError
		p := diagnostic.Position{File: path}
		if errors.As(err, &syntax) {
			p = r.position(int(syntax.Offset) - 1)
		}
		r.diags.Add(p, "invalid JSON: %v", err)
		return nil, r.diags
	}
	r.decoder = json.NewDecoder(bytes.NewReader(data))
	r.decoder.UseNumber()
	n, err := r.node()
	if err != nil {
		r.diags.Add(r.position(int(r.decoder.InputOffset())), "invalid JSON: %v", err)
	}
	return n, r.diags
}

func (r *jsonReader) position(offset int) diagnostic.Position {
	offset = max(0, min(offset, len(r.data)))
	line := sort.Search(len(r.lines), func(i int) bool { return r.lines[i] > offset })
	return diagnostic.Position{File: r.file, Line: line, Column: utf8.RuneCount(r.data[r.lines[line-1]:offset]) + 1}
}

func (r *jsonReader) nextPosition() diagnostic.Position {
	i := int(r.decoder.InputOffset())
	for i < len(r.data) && bytes.ContainsRune([]byte(" \t\r\n,:"), rune(r.data[i])) {
		i++
	}
	return r.position(i)
}

func (r *jsonReader) node() (*Node, error) {
	p := r.nextPosition()
	token, err := r.decoder.Token()
	if err != nil {
		return nil, err
	}
	n := &Node{Position: p, Value: token}
	switch token {
	case json.Delim('{'):
		fields := map[string]*Node{}
		for r.decoder.More() {
			keyPosition := r.nextPosition()
			t, err := r.decoder.Token()
			if err != nil {
				return nil, err
			}
			key, ok := t.(string)
			if !ok {
				return nil, fmt.Errorf("object key must be a string")
			}
			value, err := r.node()
			if err != nil {
				return nil, err
			}
			if _, exists := fields[key]; exists {
				r.diags.Add(keyPosition, "duplicate object key %q", key)
			}
			fields[key] = value
		}
		n.Value = fields
		_, err = r.decoder.Token()
	case json.Delim('['):
		items := []*Node{}
		for r.decoder.More() {
			value, err := r.node()
			if err != nil {
				return nil, err
			}
			items = append(items, value)
		}
		n.Value = items
		_, err = r.decoder.Token()
	}
	return n, err
}
