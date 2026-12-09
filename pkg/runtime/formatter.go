package runtime

import (
	"encoding/json"
	"fmt"
	"github.com/spf13/cobra"
	"io"
	"slices"
	"sort"
	"strings"
	"sync"
)

type Formatter interface {
	Format(w io.Writer, data []byte, hints OutputHints) error
}

var formattersMu sync.RWMutex

var formatters = map[string]Formatter{
	"":      tableFormatter{},
	"table": tableFormatter{},
	"json":  jsonFormatter{},
	"yaml":  yamlFormatter{},
	"yml":   yamlFormatter{},
	"raw":   rawFormatter{},
}

var formatterAliases = map[string]string{"yml": "yaml"}

func RegisterFormatter(name string, f Formatter) {
	formattersMu.Lock()
	defer formattersMu.Unlock()
	formatters[name] = f
}

func lookupFormatter(name string) (Formatter, bool) {
	formattersMu.RLock()
	defer formattersMu.RUnlock()
	formatter, ok := formatters[name]
	return formatter, ok
}

func FormatterNames() []string {
	formattersMu.RLock()
	defer formattersMu.RUnlock()
	canonical := []string{"table", "json", "yaml", "raw"}
	seen := map[string]struct{}{}
	names := make([]string, 0, len(formatters))
	for _, name := range canonical {
		if _, ok := formatters[name]; ok {
			names = append(names, name)
			seen[name] = struct{}{}
		}
	}
	extra := make([]string, 0)
	for name := range formatters {
		if name == "" {
			continue
		}
		if _, ok := formatterAliases[name]; ok {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		extra = append(extra, name)
	}
	sort.Strings(extra)
	names = append(names, extra...)
	return names
}

type tableFormatter struct{}

func (tableFormatter) Format(w io.Writer, data []byte, hints OutputHints) error {
	return renderTable(data, w, hints)
}

type jsonFormatter struct{}

func (jsonFormatter) Format(w io.Writer, data []byte, hints OutputHints) error {
	return renderJSON(data, w)
}

type yamlFormatter struct{}

func (yamlFormatter) Format(w io.Writer, data []byte, hints OutputHints) error {
	return renderYAML(data, w)
}

type rawFormatter struct{}

func (rawFormatter) Format(w io.Writer, data []byte, hints OutputHints) error {
	_, err := w.Write(data)
	return err
}

func NormalizeOutputFormat(format string) string {
	if format == "yml" {
		return "yaml"
	}
	if format == "" {
		return "table"
	}
	return format
}

func OutputMode(cmd *cobra.Command, allowRaw bool) (string, error) {
	format, _ := cmd.Root().PersistentFlags().GetString("output")
	format = NormalizeOutputFormat(format)
	jsonOut := false
	if cmd.Annotations[catalogCommandAnnotation] == "" {
		jsonOut, _ = cmd.Flags().GetBool("json")
	}
	if jsonOut {
		flag := cmd.Root().PersistentFlags().Lookup("output")
		if flag != nil && flag.Changed && format != "json" {
			return "json", NewUsageFault(cmd, "--json cannot be combined with a different explicit --output format", "")
		}
		format = "json"
	}
	if !allowRaw && !slices.Contains([]string{"table", "json", "yaml"}, format) {
		return format, InvalidOutputFormat(cmd, "table", "json", "yaml")
	}
	if allowRaw {
		if _, ok := lookupFormatter(format); !ok {
			return format, InvalidOutputFormat(cmd)
		}
	}
	return format, nil
}

func WriteStructuredOutput(cmd *cobra.Command, value any, format string) error {
	if format == "json" {
		encoder := json.NewEncoder(cmd.OutOrStdout())
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(value); err != nil {
			return NewOperationalError(StageLocal, "cannot write command output", "inspect the output destination", err)
		}
		return nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return NewOperationalError(StageLocal, "cannot encode command output", "inspect the command output contract", err)
	}
	return FormatOutput(data, format, cmd.OutOrStdout(), OutputHints{})
}

func FormatCommandOutput(cmd *cobra.Command, data []byte, format string, hints OutputHints) error {
	if NormalizeOutputFormat(format) == "table" && len(hints.DefaultColumns) == 0 && emptyList(data, hints.ListPath) {
		_, err := fmt.Fprintln(cmd.ErrOrStderr(), "No items found.")
		return err
	}
	return FormatOutput(data, format, cmd.OutOrStdout(), hints)
}

func ErrorOutputFormat(args []string, jsonAlias ...bool) string {
	allowJSON := len(jsonAlias) == 0 || jsonAlias[0]
	format := "table"
	jsonOut := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break
		}
		value := ""
		switch {
		case arg == "--json" || arg == "--json=true":
			jsonOut = allowJSON
		case arg == "--json=false":
			jsonOut = false
		case arg == "--output" || arg == "-o":
			if i+1 < len(args) {
				i++
				value = args[i]
			}
		case strings.HasPrefix(arg, "--output="):
			value = strings.TrimPrefix(arg, "--output=")
		case strings.HasPrefix(arg, "-o="):
			value = strings.TrimPrefix(arg, "-o=")
		case strings.HasPrefix(arg, "-o") && len(arg) > 2:
			value = arg[2:]
		}
		if value != "" {
			format = NormalizeOutputFormat(value)
		}
	}
	if jsonOut {
		return "json"
	}
	if format == "json" || format == "yaml" {
		return format
	}
	return "table"
}
