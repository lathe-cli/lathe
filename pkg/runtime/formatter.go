package runtime

import (
	"encoding/json"
	"fmt"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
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

func JSONOutputRequested(cmd *cobra.Command) bool {
	if cmd.Annotations[catalogCommandAnnotation] == "" {
		jsonOut, _ := cmd.Flags().GetBool("json")
		return jsonOut
	}
	return false
}

func OutputMode(cmd *cobra.Command, allowRaw bool) (string, error) {
	format, _ := cmd.Root().PersistentFlags().GetString("output")
	format = NormalizeOutputFormat(format)
	if JSONOutputRequested(cmd) {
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
			return defaultCommandOutput(cmd), InvalidOutputFormat(cmd)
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
	return scanOutputFormat(nil, args, allowJSON, "table")
}

func ErrorOutputFormatWithDefault(args []string, defaultFormat string) string {
	return scanOutputFormat(nil, args, true, defaultFormat)
}

func defaultCommandOutput(cmd *cobra.Command) string {
	if cmd == nil {
		return "table"
	}
	if flag := cmd.Root().PersistentFlags().Lookup("output"); flag != nil {
		return NormalizeOutputFormat(flag.DefValue)
	}
	return "table"
}

func errorOutputFormatForCommand(matched *cobra.Command, args []string) string {
	allowJSON := matched == nil || matched.Annotations[catalogCommandAnnotation] == "" || matched.Flags().Lookup("json") == nil
	return scanOutputFormat(matched, args, allowJSON, defaultCommandOutput(matched))
}

func scanOutputFormat(matched *cobra.Command, args []string, allowJSON bool, defaultFormat string) string {
	format := NormalizeOutputFormat(defaultFormat)
	if matched != nil {
		if current, err := matched.Root().PersistentFlags().GetString("output"); err == nil {
			if _, ok := lookupFormatter(NormalizeOutputFormat(current)); ok {
				format = NormalizeOutputFormat(current)
			}
		}
	}
	jsonOut := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break
		}
		if matched != nil && strings.HasPrefix(arg, "--") && len(arg) > 2 && !strings.Contains(arg, "=") {
			name := arg[2:]
			if name != "output" && (name != "json" || !allowJSON) {
				if f := lookupCommandFlag(matched, name); f != nil && f.NoOptDefVal == "" && isStringFlagType(f.Value.Type()) {
					if i+1 < len(args) {
						i++
					}
					continue
				}
			}
		}
		if matched != nil && strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && len(arg) > 1 {
			if skipNext, consumed := consumeShortFlag(matched, arg[1:]); consumed {
				if skipNext && i+1 < len(args) {
					i++
				}
				continue
			}
		}
		value := ""
		hasValue := false
		switch {
		case arg == "--json" || arg == "--json=true":
			jsonOut = allowJSON
		case arg == "--json=false":
			jsonOut = false
		case arg == "--output" || arg == "-o":
			if i+1 < len(args) {
				i++
				value = args[i]
				hasValue = true
			}
		case strings.HasPrefix(arg, "--output="):
			value = strings.TrimPrefix(arg, "--output=")
			hasValue = true
		case strings.HasPrefix(arg, "-o="):
			value = strings.TrimPrefix(arg, "-o=")
			hasValue = true
		case strings.HasPrefix(arg, "-o") && len(arg) > 2:
			value = arg[2:]
			hasValue = true
		}
		if hasValue {
			normalized := NormalizeOutputFormat(value)
			if _, ok := lookupFormatter(normalized); ok {
				format = normalized
			}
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

func lookupCommandFlag(cmd *cobra.Command, name string) *pflag.Flag {
	if f := cmd.Flags().Lookup(name); f != nil {
		return f
	}
	if f := cmd.InheritedFlags().Lookup(name); f != nil {
		return f
	}
	return cmd.Root().PersistentFlags().Lookup(name)
}

func lookupCommandShorthand(cmd *cobra.Command, short string) *pflag.Flag {
	if f := cmd.Flags().ShorthandLookup(short); f != nil {
		return f
	}
	if f := cmd.InheritedFlags().ShorthandLookup(short); f != nil {
		return f
	}
	return cmd.Root().PersistentFlags().ShorthandLookup(short)
}

func isStringFlagType(typ string) bool {
	switch typ {
	case "string", "stringSlice", "stringArray", "stringToString":
		return true
	default:
		return false
	}
}

func consumeShortFlag(cmd *cobra.Command, cluster string) (skipNext, consumed bool) {
	for idx := 0; idx < len(cluster); idx++ {
		ch := cluster[idx : idx+1]
		if ch == "o" {
			return false, false
		}
		f := lookupCommandShorthand(cmd, ch)
		if f == nil {
			return false, false
		}
		if f.NoOptDefVal != "" {
			continue
		}
		if !isStringFlagType(f.Value.Type()) {
			return false, false
		}
		if idx == len(cluster)-1 {
			return true, true
		}
		return false, true
	}
	return false, false
}
