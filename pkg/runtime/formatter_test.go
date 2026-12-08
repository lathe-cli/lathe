package runtime

import (
	"bytes"
	"encoding/json"
	"errors"
	"github.com/spf13/cobra"
	"io"
	"reflect"
	"strings"
	"sync"
	"testing"
	"unicode"

	"github.com/lathe-cli/lathe/internal/testutil"
)

func TestFormatOutput_JSON(t *testing.T) {
	var buf bytes.Buffer
	err := FormatOutput([]byte(`{"name":"alice"}`), "json", &buf, OutputHints{})
	testutil.Require(t, err == nil, "%v", err)
	want := "{\n  \"name\": \"alice\"\n}\n"
	if buf.String() != want {
		t.Errorf("got %q, want %q", buf.String(), want)
	}
}

func TestFormatOutput_YAML(t *testing.T) {
	var buf bytes.Buffer
	err := FormatOutput([]byte(`{"name":"alice"}`), "yaml", &buf, OutputHints{})
	testutil.Require(t, err == nil, "%v", err)
	want := "name: alice\n"
	if buf.String() != want {
		t.Errorf("got %q, want %q", buf.String(), want)
	}
}

func TestFormatOutput_Raw(t *testing.T) {
	var buf bytes.Buffer
	err := FormatOutput([]byte("hello"), "raw", &buf, OutputHints{})
	testutil.Require(t, err == nil, "%v", err)
	if buf.String() != "hello" {
		t.Errorf("got %q, want hello", buf.String())
	}
}

func TestFormatOutput_EmptyData(t *testing.T) {
	err := FormatOutput(nil, "json", io.Discard, OutputHints{})
	testutil.Require(t, err == nil, "empty data should not error: %v", err)
}

func TestFormatOutput_UnknownFormat(t *testing.T) {
	err := FormatOutput([]byte("x"), "csv", io.Discard, OutputHints{})
	testutil.Require(t, err != nil, "expected error for unknown format")
}

func TestFormatOutput_TableUsesNestedListPath(t *testing.T) {
	var buf bytes.Buffer
	data := []byte(`{"data":{"sessionList":{"nodes":[{"id":"s1","name":"alpha"},{"id":"s2","name":"beta"}]}}}`)
	err := FormatOutput(data, "table", &buf, OutputHints{
		ListPath:       "data.sessionList.nodes",
		DefaultColumns: []string{"id", "name"},
	})
	testutil.Require(t, err == nil, "%v", err)
	got := buf.String()
	for _, want := range []string{"ID", "NAME", "s1", "alpha", "s2", "beta"} {
		testutil.Require(t, strings.Contains(got, want), "table output missing %q:\n%s", want, got)
	}
}

func TestFormatOutput_TableUsesConfiguredColumnLabels(t *testing.T) {
	var buf bytes.Buffer
	data := []byte(`{"items":[{"resourceId":"r1","createdAt":"2026-08-28","status":"active","details":{"owner":{"profile":{"contact":{"display name":"Alice Smith","user-name":"alice"}}}}}]}`)
	err := FormatOutput(data, "table", &buf, OutputHints{
		ListPath:       "items",
		DefaultColumns: []string{"resourceId", "createdAt", "status", "details.owner.profile.contact.display name", "details.owner.profile.contact.user-name"},
		ColumnLabels: map[string]string{
			"resourceId": "Resource ID",
			"createdAt":  "Created at",
			"status":     "Status",
			"details.owner.profile.contact.display name": "Display name",
			"details.owner.profile.contact.user-name":    "User",
		},
	})
	testutil.Require(t, err == nil, "%v", err)
	got := buf.String()
	for _, want := range []string{"Resource ID", "Created at", "Status", "Display name", "User", "r1", "2026-08-28", "active", "Alice Smith", "alice"} {
		testutil.Require(t, strings.Contains(got, want), "table output missing %q:\n%s", want, got)
	}
}

func TestFormatOutput_TableAlignsDisplayColumns(t *testing.T) {
	cells := []struct {
		text  string
		width int
	}{
		{"abcd", 4},
		{"勿删", 4},
		{"ＡＢ", 4},
		{"東京", 4},
		{"한글", 4},
		{"e\u0301", 1},
		{"🇨🇳", 2},
		{"👩‍💻", 2},
		{"勿删-测试", 9},
		{"", 0},
	}
	rows := make([]map[string]string, len(cells))
	for i, cell := range cells {
		rows[i] = map[string]string{"name": cell.text, "status": "ok"}
	}
	rows = append(rows, map[string]string{"status": "ok"})
	data, err := json.Marshal(rows)
	testutil.Require(t, err == nil, "%v", err)
	for _, header := range []struct {
		text  string
		width int
	}{
		{"NAME", 4},
		{"资源显示名称", 12},
	} {
		for _, format := range []string{"", "table"} {
			t.Run(header.text+"/"+format, func(t *testing.T) {
				var buf bytes.Buffer
				err := FormatOutput(data, format, &buf, OutputHints{
					DefaultColumns: []string{"name", "status"},
					ColumnLabels:   map[string]string{"name": header.text},
				})
				testutil.Require(t, err == nil, "%v", err)
				columnWidth := max(9, header.width)
				want := header.text + strings.Repeat(" ", columnWidth-header.width+2) + "STATUS\n"
				for _, cell := range cells {
					want += cell.text + strings.Repeat(" ", columnWidth-cell.width+2) + "ok\n"
				}
				want += strings.Repeat(" ", columnWidth+2) + "ok\n"
				if buf.String() != want {
					t.Fatalf("table columns are misaligned:\ngot  %q\nwant %q", buf.String(), want)
				}
			})
		}
	}
}

func TestFormatOutput_TableWriterError(t *testing.T) {
	reader, writer := io.Pipe()
	defer func() { _ = writer.Close() }()
	want := errors.New("output unavailable")
	testutil.NoError(t, reader.CloseWithError(want))
	err := FormatOutput([]byte(`[{"name":"勿删"}]`), "table", writer, OutputHints{})
	testutil.Require(t, errors.Is(err, want), "FormatOutput error = %v, want %v", err, want)
}

func TestFormatOutput_TableUsesExactCurrencyFormats(t *testing.T) {
	var buf bytes.Buffer
	data := []byte(`{"items":[{"amount":1000000},{"amount":1234567},{"amount":1},{"amount":-5000000},{"amount":9007199254740993},{"amount":"2500000"},{"amount":1.25}]}`)
	err := FormatOutput(data, "table", &buf, OutputHints{
		ListPath:       "items",
		DefaultColumns: []string{"amount"},
		ColumnFormats: map[string]ColumnFormat{
			"amount": {
				Kind:              "currency",
				Currency:          "USD",
				SourceScale:       6,
				Grouping:          true,
				MinFractionDigits: 2,
				MaxFractionDigits: 6,
			},
		},
	})
	testutil.Require(t, err == nil, "%v", err)
	want := "               AMOUNT\n" +
		"                $1.00\n" +
		"            $1.234567\n" +
		"            $0.000001\n" +
		"               -$5.00\n" +
		"$9,007,199,254.740993\n" +
		"                $2.50\n" +
		"                 1.25\n"
	if buf.String() != want {
		t.Fatalf("table output = %q, want %q", buf.String(), want)
	}
}

func TestFormatOutput_TableRightAlignsConfiguredColumns(t *testing.T) {
	var buf bytes.Buffer
	data := []byte(`{"items":[{"name":"alpha","count":9},{"name":"beta","count":120}]}`)
	err := FormatOutput(data, "table", &buf, OutputHints{
		ListPath:       "items",
		DefaultColumns: []string{"name", "count"},
		ColumnAlignments: map[string]string{
			"count": "right",
		},
	})
	testutil.Require(t, err == nil, "%v", err)
	want := "NAME   COUNT\nalpha      9\nbeta     120\n"
	if buf.String() != want {
		t.Fatalf("table output = %q, want %q", buf.String(), want)
	}
}

func TestFormatOutput_CurrencyAlignmentOverride(t *testing.T) {
	data := []byte(`{"items":[{"amount":1000000},{"amount":1234567}]}`)
	hints := OutputHints{
		ListPath:       "items",
		DefaultColumns: []string{"amount"},
		ColumnFormats: map[string]ColumnFormat{
			"amount": {Kind: "currency", Currency: "USD", SourceScale: 6, Grouping: true, MinFractionDigits: 2, MaxFractionDigits: 6},
		},
		ColumnAlignments: map[string]string{"amount": "left"},
	}
	var buf bytes.Buffer
	testutil.NoError(t, FormatOutput(data, "table", &buf, hints))
	want := "AMOUNT\n$1.00\n$1.234567\n"
	if buf.String() != want {
		t.Fatalf("table output = %q, want %q", buf.String(), want)
	}
}

func TestFormatOutput_TableWithFormatsDumpsRawOnTrailingData(t *testing.T) {
	data := []byte(`{"items":[{"amount":1000000}]}{"error":"tail"}`)
	var buf bytes.Buffer
	err := FormatOutput(data, "table", &buf, OutputHints{
		ListPath:       "items",
		DefaultColumns: []string{"amount"},
		ColumnFormats: map[string]ColumnFormat{
			"amount": {Kind: "currency", Currency: "USD", SourceScale: 6, MinFractionDigits: 2, MaxFractionDigits: 6},
		},
	})
	testutil.Require(t, err == nil, "%v", err)
	if buf.String() != string(data) {
		t.Fatalf("table output = %q, want raw payload", buf.String())
	}
}

func TestFormatOutput_CurrencyFormatIsTableOnly(t *testing.T) {
	data := []byte(`{"amount":1000000}`)
	hints := OutputHints{
		DefaultColumns: []string{"amount"},
		ColumnFormats: map[string]ColumnFormat{
			"amount": {Kind: "currency", Currency: "USD", SourceScale: 6, MinFractionDigits: 2, MaxFractionDigits: 6},
		},
	}
	for _, format := range []string{"json", "raw"} {
		var buf bytes.Buffer
		testutil.NoError(t, FormatOutput(data, format, &buf, hints))
		if !strings.Contains(buf.String(), "1000000") || strings.Contains(buf.String(), "$1.00") {
			t.Fatalf("%s output changed: %q", format, buf.String())
		}
	}
}

func TestRegisterFormatter(t *testing.T) {
	RegisterFormatter("custom", rawFormatter{})
	defer delete(formatters, "custom")

	var buf bytes.Buffer
	testutil.NoError(t, FormatOutput([]byte("test"), "custom", &buf, OutputHints{}))
	if buf.String() != "test" {
		t.Errorf("got %q, want test", buf.String())
	}
}

func TestFormatterNames(t *testing.T) {
	RegisterFormatter("custom", rawFormatter{})
	defer delete(formatters, "custom")

	got := FormatterNames()
	want := []string{"table", "json", "yaml", "raw", "custom"}
	testutil.Require(t, len(got) == len(want), "got %v, want %v", got, want)
	for i := range want {
		testutil.Require(t, got[i] == want[i], "got %v, want %v", got, want)
	}
}

func TestRegisterFormatter_ConcurrentAccess(t *testing.T) {
	const name = "concurrent-test"
	defer func() { formattersMu.Lock(); defer formattersMu.Unlock(); delete(formatters, name) }()
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 100 {
				RegisterFormatter(name, rawFormatter{})
				if err := FormatOutput([]byte("value"), name, io.Discard, OutputHints{}); err != nil {
					t.Error(err)
				}
				FormatterNames()
			}
		})
	}
	wg.Wait()
}

func TestTableTerminalSafety(t *testing.T) {
	for _, sequence := range []string{"\x1b[31mred\x1b[0m", "\x1b]52;c;clipboard\a", "\x1b]52;c;clipboard\x1b\\", "\u009d52;c;clipboard\u009c", "\u009b31mred\u009b0m", "\u202e\u2066\u2069\x00\x07"} {
		var fallback bytes.Buffer
		if err := FormatOutput([]byte("before"+sequence+"after"), "table", &fallback, OutputHints{}); err != nil {
			t.Fatal(err)
		}
		if strings.ContainsAny(fallback.String(), "\x1b\a\u009b\u009d\u009c\u202e\u2066\u2069\x00") || strings.Contains(fallback.String(), "clipboard") {
			t.Fatalf("unsafe non-JSON table: %q", fallback.String())
		}
		data, err := json.Marshal([]map[string]string{{"name": "before" + sequence + "after\r\n\tend", "state": "ok"}})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := FormatOutput(data, "table", &out, OutputHints{DefaultColumns: []string{"name", "state"}, ColumnLabels: map[string]string{"name": "\x1b[31mName\x1b[0m"}}); err != nil {
			t.Fatal(err)
		}
		if strings.ContainsAny(out.String(), "\x1b\x00\x07\u009b\u009d\u009c\u202e\u2066\u2069\r\t") || strings.Contains(out.String(), "clipboard") || strings.Count(out.String(), "\n") != 2 {
			t.Fatalf("unsafe table: %q", out.String())
		}
		lines := strings.Split(out.String(), "\n")
		if strings.Index(lines[0], "STATE") != strings.Index(lines[1], "ok") {
			t.Fatalf("unaligned sanitized cells: %q", out.String())
		}
	}
}

func TestTableEmptyListContract(t *testing.T) {
	for _, data := range []string{`[]`, `{"items":[]}`, `{"data":{"rows":[]}}`} {
		path := ""
		if strings.Contains(data, "data") {
			path = "data.rows"
		}
		for _, columns := range [][]string{nil, {"id", "name"}} {
			var out, stderr bytes.Buffer
			cmd := &cobra.Command{Use: "demo"}
			cmd.SetOut(&out)
			cmd.SetErr(&stderr)
			if err := FormatCommandOutput(cmd, []byte(data), "table", OutputHints{ListPath: path, DefaultColumns: columns}); err != nil {
				t.Fatal(err)
			}
			if len(columns) > 0 {
				if out.String() != "ID  NAME\n" || stderr.Len() != 0 {
					t.Fatalf("out=%q stderr=%q", out.String(), stderr.String())
				}
			} else if out.Len() != 0 || stderr.String() != "No items found.\n" {
				t.Fatalf("out=%q stderr=%q", out.String(), stderr.String())
			}
		}
	}
	for _, data := range []string{`{}`, `42`, `"scalar"`, `null`} {
		var out bytes.Buffer
		if err := FormatOutput([]byte(data), "table", &out, OutputHints{}); err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(out.String()) != data {
			t.Fatalf("non-list changed: %q", out.String())
		}
	}
}

func TestTableFallbackTerminalSafety(t *testing.T) {
	bad := "before\u009d52;c;clipboard\u009c\u202eafter"
	cases := []struct {
		name  string
		value any
		path  string
	}{
		{"scalar", bad, ""},
		{"primitive array", []string{bad}, ""},
		{"nested object", map[string]any{"nested": []string{bad}}, ""},
		{"nested rows", []any{map[string]any{"nested": []string{bad}}}, ""},
		{"missing path", map[string]any{"other": bad}, "rows"},
		{"non-array path", map[string]any{"rows": bad}, "rows"},
		{"object key", map[string]any{bad: []string{"safe"}}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data, err := json.Marshal(tc.value)
			if err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			if err := FormatOutput(data, "table", &out, OutputHints{ListPath: tc.path}); err != nil {
				t.Fatal(err)
			}
			for _, r := range out.String() {
				if r != '\n' && (!unicode.IsGraphic(r)) {
					t.Fatalf("unsafe fallback: %q", out.String())
				}
			}
			var before, after any
			if err := json.Unmarshal(data, &before); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(out.Bytes(), &after); err != nil {
				t.Fatalf("invalid fallback JSON: %q: %v", out.String(), err)
			}
			if !reflect.DeepEqual(before, after) {
				t.Fatalf("fallback lost data: %q", out.String())
			}
			for _, format := range []string{"json", "raw"} {
				out.Reset()
				if err := FormatOutput(data, format, &out, OutputHints{ListPath: tc.path}); err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(out.String(), "\u202e") {
					t.Fatalf("%s machine output changed: %q", format, out.String())
				}
			}
		})
	}
}
