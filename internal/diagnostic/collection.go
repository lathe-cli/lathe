package diagnostic

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

type Position struct {
	File   string
	Line   int
	Column int
}

type Entry struct {
	Position Position
	Message  string
}

type Collection []Entry

func (c *Collection) Add(p Position, format string, args ...any) {
	*c = append(*c, Entry{Position: p, Message: fmt.Sprintf(format, args...)})
}

func (c Collection) Err() error {
	if len(c) == 0 {
		return nil
	}
	return c
}

func (c Collection) Error() string {
	entries := slices.Clone(c)
	slices.SortFunc(entries, func(a, b Entry) int {
		return cmp.Or(cmp.Compare(a.Position.File, b.Position.File), cmp.Compare(a.Position.Line, b.Position.Line), cmp.Compare(a.Position.Column, b.Position.Column), cmp.Compare(a.Message, b.Message))
	})
	entries = slices.Compact(entries)
	lines := make([]string, len(entries))
	for i, e := range entries {
		where := Identifier(e.Position.File)
		if e.Position.Line > 0 && e.Position.Column > 0 {
			where += fmt.Sprintf(":%d:%d", e.Position.Line, e.Position.Column)
		}
		lines[i] = where + ": " + e.Message
	}
	return strings.Join(lines, "\n")
}
