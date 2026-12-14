package document

import (
	"strings"
	"testing"
)

func TestReadJSONKeepsJSONSyntaxAndPositions(t *testing.T) {
	input := "\t{\n  \"é\": {\"value\": \"\\/items\\ud83d\\ude00\"},\n  \"" + strings.Repeat("a", 1025) + "\": true\n}"
	n, diags := Read("spec.json", []byte(input))
	if len(diags) != 0 {
		t.Fatal(diags)
	}
	value := n.Get("é", "value")
	if value.Text() != "/items😀" || value.Position.Line != 2 || value.Position.Column != 18 {
		t.Fatalf("value or position changed: %+v", value)
	}
}

func TestReadYAMLStringsAndAliases(t *testing.T) {
	input := "base: &base {NO: off, enabled: true, disabled: False}\nvalues:\n  <<: *base\n  NO: on\n  '<<': yes\n"
	n, diags := Read("spec.yaml", []byte(input))
	if len(diags) != 0 {
		t.Fatal(diags)
	}
	value := n.Get("values")
	if value.Get("NO").Value != "on" || value.Get("<<").Value != "yes" || value.Get("enabled").Value != true || value.Get("disabled").Value != false {
		t.Fatalf("YAML string, boolean, or merge changed: %+v", value.Fields())
	}
}

func TestReadRejectsAmbiguousOrUnboundedDocuments(t *testing.T) {
	for _, tc := range []struct{ name, input string }{
		{"byte-expansion.yaml", "a: &a " + strings.Repeat("x", 20000) + "\nb: [" + strings.Repeat("*a,", 100) + "]\n"},
		{"duplicate.yaml", "a: 1\na: 2\n"},
		{"cycle.yaml", "a: &a [*a]\n"},
		{"merge-cycle.yaml", "a: &a {<<: *a}\n"},
		{"trailing.json", `{} {}`},
		{"expansion.yaml", "a: &a [0, 0, 0, 0, 0]\nb: &b [*a, *a, *a, *a, *a]\nc: &c [*b, *b, *b, *b, *b]\nd: &d [*c, *c, *c, *c, *c]\ne: &e [*d, *d, *d, *d, *d]\nf: [*e, *e, *e, *e, *e]\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, diags := Read(tc.name, []byte(tc.input)); len(diags) == 0 {
				t.Fatal("invalid or unbounded document accepted")
			}
		})
	}
}

func TestReadKeepsExistingDocumentSelection(t *testing.T) {
	for _, tc := range []struct{ name, input string }{
		{"duplicate.json", `{"a":1,"a":2}`},
		{"documents.yaml", "a: 2\n---\nb: 3\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n, diags := Read(tc.name, []byte(tc.input))
			if len(diags) != 0 {
				t.Fatal(diags)
			}
			var got struct {
				A int `json:"a"`
			}
			if diags := Decode(n, &got); len(diags) != 0 || got.A != 2 || n.Get("b") != nil {
				t.Fatalf("document selection changed: %+v %v", got, diags)
			}
		})
	}
}
