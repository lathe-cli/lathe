package lathe

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/lathe-cli/lathe/internal/diagnostic"
	"github.com/lathe-cli/lathe/pkg/config"
	"github.com/lathe-cli/lathe/pkg/runtime"
)

func commandsCmd(m *config.Manifest) *cobra.Command {
	var jsonOut bool
	var includeHidden bool
	cmd := &cobra.Command{
		Use:   "commands [<prefix...>]",
		Short: "List generated commands",

		RunE: func(cmd *cobra.Command, args []string) error {
			format, err := runtime.OutputMode(cmd, false)
			if err != nil {
				return err
			}
			catalog := runtime.BuildCatalog(cmd.Root(), catalogOptions(m, includeHidden))
			if len(args) > 0 {
				prefix := strings.Fields(strings.Join(args, " "))
				filtered := make([]runtime.CatalogCommand, 0)
				for _, entry := range catalog.Commands {
					paths := [][]string{entry.Path, append([]string{entry.Service}, entry.Path...)}
					for _, path := range paths {
						if len(prefix) > 0 && len(path) >= len(prefix) && slices.Equal(path[:len(prefix)], prefix) {
							filtered = append(filtered, entry)
							break
						}
					}
				}
				if len(filtered) == 0 {
					return runtime.NewUsageFault(cmd, "no generated commands match that prefix", fmt.Sprintf("run `%s commands` to list paths, or `%s search \"<intent>\"` to find a command", diagnostic.Identifier(cmd.Root().Name()), diagnostic.Identifier(cmd.Root().Name())))
				}
				catalog.Commands = filtered
			}
			if format != "table" {
				return runtime.WriteStructuredOutput(cmd, catalog, format)
			}
			for i, entry := range catalog.Commands {
				if i > 0 {
					fmt.Fprintln(cmd.OutOrStdout())
				}
				writeCommandSummary(cmd, entry)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Emit catalog JSON")
	cmd.Flags().BoolVar(&includeHidden, "include-hidden", false, "Include hidden commands")
	cmd.AddCommand(commandsShowCmd(m), commandsSchemaCmd())
	return cmd
}

func commandsShowCmd(m *config.Manifest) *cobra.Command {
	var jsonOut bool
	var includeHidden bool
	var bodyPath string
	cmd := &cobra.Command{
		Use:   "show <path...>",
		Short: "Show one generated command",
		Args:  runtime.UsageArgs(cobra.MinimumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			cmdPath := strings.Fields(strings.Join(args, " "))
			format, err := runtime.OutputMode(cmd, false)
			if err != nil {
				return err
			}
			if cmd.Flags().Changed("body-path") {
				detail, ok, err := runtime.FindCatalogBodyPath(cmd.Root(), cmdPath, bodyPath, catalogOptions(m, includeHidden))
				if !ok {
					name := diagnostic.Identifier(cmd.Root().Name())
					return runtime.UsageError(cmd, runtime.WithUsageDetail(
						fmt.Errorf("generated command not found"),
						fmt.Sprintf("no generated command at that path; run `%s search \"<intent>\"` or `%s commands` to list paths", name, name),
					))
				}
				if err != nil {
					return runtime.UsageError(cmd, err)
				}
				if format != "table" {
					return runtime.WriteStructuredOutput(cmd, detail, format)
				}
				return writeBodyPathDetail(cmd, detail)
			}
			entry, ok := runtime.FindCatalogCommand(cmd.Root(), cmdPath, catalogOptions(m, includeHidden))
			if !ok {
				name := diagnostic.Identifier(cmd.Root().Name())
				return runtime.UsageError(cmd, runtime.WithUsageDetail(
					fmt.Errorf("generated command not found"),
					fmt.Sprintf("no generated command at that path; run `%s search \"<intent>\"` or `%s commands` to list paths", name, name),
				))
			}
			if format != "table" {
				return runtime.WriteStructuredOutput(cmd, entry, format)
			}
			return writeCommandContract(cmd, entry)
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Emit command JSON")
	cmd.Flags().BoolVar(&includeHidden, "include-hidden", false, "Include hidden commands")
	cmd.Flags().StringVar(&bodyPath, "body-path", "", "Inspect one request-body schema path")
	return cmd
}

func writeBodyPathDetail(cmd *cobra.Command, detail runtime.CatalogBodyPath) error {
	var b strings.Builder
	pathLabel := detail.BodyPath
	if pathLabel == "" {
		pathLabel = "(root)"
	}
	fmt.Fprintf(&b, "%s  %s (%s", strings.Join(detail.Command, " "), pathLabel, detail.Type)
	if detail.Ref != "" {
		fmt.Fprintf(&b, ", %s", detail.Ref)
	}
	if detail.Required {
		b.WriteString(", required")
	}
	b.WriteString(")\n")
	if len(detail.Enum) > 0 {
		fmt.Fprintf(&b, "Values: %s\n", strings.Join(detail.Enum, ", "))
	}
	if len(detail.Fields) > 0 {
		b.WriteString("\nFields:\n")
		tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
		for _, field := range detail.Fields {
			meta := field.Type
			if field.Ref != "" {
				meta += " (" + field.Ref + ")"
			}
			if field.Required {
				meta += ", required"
			}
			if field.HasFields {
				meta += ", nested"
			}
			fmt.Fprintf(tw, "  %s\t%s\t%s\n", field.Path, meta, field.Setter)
		}
		_ = tw.Flush()
	}
	_, err := io.WriteString(cmd.OutOrStdout(), b.String())
	return err
}

func writeCommandContract(cmd *cobra.Command, entry runtime.CatalogCommand) error {
	var content strings.Builder
	w := &content
	fmt.Fprintln(w, strings.Join(entry.Path, " "))
	if entry.Summary != "" {
		fmt.Fprintf(w, "  %s\n", entry.Summary)
	}
	if desc := strings.TrimSpace(entry.Description); desc != "" && desc != strings.TrimSpace(entry.Summary) {
		fmt.Fprintf(w, "\n%s\n", desc)
	}
	if len(entry.Aliases) > 0 {
		fmt.Fprintf(w, "\nAliases: %s\n", strings.Join(entry.Aliases, ", "))
	}
	if len(entry.Shortcuts) > 0 {
		fmt.Fprintln(w, "\nShortcuts:")
		for _, s := range entry.Shortcuts {
			name := s.Use
			if s.Scope == "group" {
				name = strings.Join(entry.Path[:len(entry.Path)-1], " ") + " " + name
			}
			fmt.Fprintf(w, "  %s\n", name)
		}
	}
	if entry.Kind == "custom" {
		fmt.Fprintf(w, "\nUsage: %s\nOutput formats: %s\n", strings.TrimSpace(strings.Join(entry.Path[:len(entry.Path)-1], " ")+" "+entry.Use), strings.Join(entry.Output.Formats, ", "))
	}
	if entry.HTTP.Method != "" {
		fmt.Fprintf(w, "\nHTTP: %s %s\n", entry.HTTP.Method, entry.HTTP.PathTemplate)
		if entry.HTTP.DefaultHostname != "" {
			fmt.Fprintf(w, "  Host: %s\n", entry.HTTP.DefaultHostname)
		}
	}
	if entry.Workflow != nil {
		fmt.Fprintln(w, "\nWorkflow:")
		for _, step := range entry.Workflow.Steps {
			fmt.Fprintf(w, "  %s  %s %s\n", step.ID, step.HTTP.Method, step.HTTP.PathTemplate)
		}
	}
	fmt.Fprintf(w, "\nAuth: required=%t\n", entry.Auth.Required)
	for _, requirement := range entry.Auth.Requirements {
		for _, scheme := range requirement.Schemes {
			fmt.Fprintf(w, "  %s\n", scheme.String())
		}
	}
	if len(entry.Auth.Scopes) > 0 {
		fmt.Fprintf(w, "  Scopes: %s\n", strings.Join(entry.Auth.Scopes, ", "))
	}
	fmt.Fprintf(w, "\nExecution: %s\n", entry.Mutation)
	if entry.DryRun != nil {
		if entry.DryRun.Flag != "" {
			fmt.Fprintf(w, "  Preview: --%s (%s)\n", entry.DryRun.Flag, entry.DryRun.Mode)
		} else {
			fmt.Fprintf(w, "  Preview: %s\n", entry.DryRun.Mode)
		}
	}

	target, _, _ := cmd.Root().Find(entry.Path)
	if len(entry.Flags) > 0 || target != nil && target.Flags().HasAvailableFlags() {
		fmt.Fprintln(w, "\nFlags:")
		table := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		for _, f := range entry.Flags {
			syntax := "--" + f.Flag
			if f.Position > 0 {
				syntax = f.Argument + " | " + syntax
			}
			details := []string{}
			if f.Required {
				details = append(details, "required")
			}
			if f.Default != "" {
				details = append(details, "default="+f.Default)
			}
			if len(f.Enum) > 0 {
				details = append(details, "enum="+strings.Join(f.Enum, ","))
			}
			if len(f.InputModes) > 0 {
				details = append(details, "input_modes="+strings.Join(f.InputModes, ","))
			}
			fmt.Fprintf(table, "  %s\t%s\t%s\t%s\n", syntax, f.Type, strings.Join(details, "; "), f.Help)
		}
		if target != nil {
			target.Flags().VisitAll(func(flag *pflag.Flag) {
				if flag.Hidden || flag.Name == "help" {
					return
				}
				for _, catalogFlag := range entry.Flags {
					if catalogFlag.Flag == flag.Name {
						return
					}
				}
				fmt.Fprintf(table, "  --%s\t%s\t\t%s\n", flag.Name, flag.Value.Type(), flag.Usage)
			})
		}
		_ = table.Flush()
	}
	if entry.Body != nil {
		if entry.Body.EmptyObject {
			fmt.Fprintf(w, "\nBody: optional (defaults to {}), %s\n", entry.Body.MediaType)
		} else {
			fmt.Fprintf(w, "\nBody: required=%t, %s\n", entry.Body.Required, entry.Body.MediaType)
		}
		for _, f := range entry.Flags {
			if f.Location == "body" {
				fmt.Fprintf(w, "  --%s\n", f.Flag)
			}
		}
		if len(entry.Body.Preset) > 0 {
			fmt.Fprintf(w, "  Fixed fields: %s\n", entry.Body.Preset)
		}
		if flags := entry.Body.Flags; flags != nil {
			fmt.Fprintf(w, "  --%s, --%s, --%s\n", flags.File, flags.Set, flags.SetStr)
		}
		if len(entry.Body.SetOnlyFields) > 0 {
			fmt.Fprintf(w, "  set_only_fields: %s\n", strings.Join(entry.Body.SetOnlyFields, ", "))
		}
	}
	writeCommandExamples(w, entry)
	_, err := io.WriteString(cmd.OutOrStdout(), content.String())
	if err != nil {
		return runtime.NewOperationalError(runtime.StageLocal, "cannot write the command contract", "inspect the output destination", err)
	}
	return nil
}

func writeCommandExamples(w io.Writer, entry runtime.CatalogCommand) {
	examples := entry.Examples
	if len(examples) == 0 && strings.TrimSpace(entry.Example) != "" {
		examples = []runtime.CommandExample{{Command: entry.Example}}
	}
	filtered := make([]runtime.CommandExample, 0, len(examples))
	for _, ex := range examples {
		cmdText := strings.TrimRight(ex.Command, "\r\n")
		summary := strings.TrimSpace(ex.Summary)
		if strings.TrimSpace(cmdText) == "" && summary == "" {
			continue
		}
		if len(filtered) > 0 && summary == "" && strings.TrimSpace(filtered[len(filtered)-1].Summary) == "" && strings.TrimSpace(filtered[len(filtered)-1].Command) == strings.TrimSpace(cmdText) {
			continue
		}
		filtered = append(filtered, runtime.CommandExample{Summary: summary, Command: cmdText})
	}
	if len(filtered) == 0 {
		return
	}
	fmt.Fprintln(w, "\nExamples:")
	for _, ex := range filtered {
		if ex.Summary != "" && !strings.HasPrefix(strings.TrimSpace(ex.Command), "# "+ex.Summary) {
			fmt.Fprintf(w, "  # %s\n", ex.Summary)
		}
		lines := normalizeExampleLines(ex.Command)
		for _, line := range lines {
			if line == "" {
				fmt.Fprintln(w)
				continue
			}
			fmt.Fprintf(w, "  %s\n", line)
		}
	}
}

func normalizeExampleLines(raw string) []string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(raw, "\n")
	start := 0
	for start < len(lines) && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	end := len(lines)
	for end > start && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	lines = lines[start:end]
	if len(lines) == 0 {
		return nil
	}
	commonIndent := -1
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		indent := 0
		for indent < len(line) && line[indent] == ' ' {
			indent++
		}
		if commonIndent == -1 || indent < commonIndent {
			commonIndent = indent
		}
	}
	if commonIndent > 0 {
		for i, line := range lines {
			if len(line) >= commonIndent {
				lines[i] = strings.TrimRight(line[commonIndent:], " \t")
			} else {
				lines[i] = ""
			}
		}
	} else {
		for i, line := range lines {
			lines[i] = strings.TrimRight(line, " \t")
		}
	}
	return lines
}

func commandsSchemaCmd() *cobra.Command {
	var jsonOut bool
	cmd := &cobra.Command{
		Use:   "schema",
		Short: "Print the catalog meta-schema, not a command contract",
		Long:  "Print the catalog meta-schema. To inspect one command, run commands show <path...> --json.",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return nil
			}
			name := diagnostic.Identifier(cmd.Root().Name())
			hint := fmt.Sprintf("run `%s commands schema` for the catalog meta-schema, or `%s search \"<intent>\"` to find a command", name, name)
			if entry, ok := runtime.FindCatalogCommand(cmd.Root(), strings.Fields(strings.Join(args, " ")), runtime.CatalogOptions{}); ok {
				hint = fmt.Sprintf("run `%s commands show %s --json` to inspect that command", name, diagnostic.Identifier(strings.Join(entry.Path, " ")))
			}
			return runtime.NewUsageFault(cmd, name+" commands schema takes no arguments and prints the catalog meta-schema", hint)
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			schema := runtime.CatalogSchemaDocument()
			format, err := runtime.OutputMode(cmd, false)
			if err != nil {
				return err
			}
			if format != "table" {
				return runtime.WriteStructuredOutput(cmd, schema, format)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "catalog schema %d\n", schema.CatalogSchemaVersion)
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Emit schema JSON")
	return cmd
}

func searchCmd(m *config.Manifest) *cobra.Command {
	var jsonOut bool
	var limit int
	cmd := &cobra.Command{
		Use:   "search <query>",
		Short: "Search generated commands",
		Args:  runtime.UsageArgs(cobra.MinimumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			query := strings.Join(args, " ")
			if strings.TrimSpace(query) == "" {
				return runtime.UsageError(cmd, runtime.WithUsageDetail(
					fmt.Errorf("empty search query"),
					"search query must not be empty",
				))
			}
			results := runtime.SearchCatalog(cmd.Root(), query, runtime.SearchOptions{
				CatalogOptions: catalogOptions(m, false),
				Limit:          limit,
			})
			format, err := runtime.OutputMode(cmd, false)
			if err != nil {
				return err
			}
			if format != "table" {
				return runtime.WriteStructuredOutput(cmd, results, format)
			}
			if len(results) == 0 {
				fmt.Fprintln(cmd.ErrOrStderr(), "No matching commands found.")
				return nil
			}
			for i, result := range results {
				if i > 0 {
					fmt.Fprintln(cmd.OutOrStdout())
				}
				writeCommandSummary(cmd, result.Command)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Emit search results JSON")
	cmd.Flags().IntVar(&limit, "limit", runtime.DefaultSearchLimit, "Maximum number of results")
	return cmd
}

func catalogOptions(m *config.Manifest, includeHidden bool) runtime.CatalogOptions {
	return runtime.CatalogOptions{
		CLIName:       m.CLI.Name,
		CLIVersion:    catalogCLIVersion(),
		IncludeHidden: includeHidden,
	}
}

func writeCommandSummary(cmd *cobra.Command, entry runtime.CatalogCommand) {
	fmt.Fprintln(cmd.OutOrStdout(), strings.Join(entry.Path, " "))
	if entry.Summary != "" {
		fmt.Fprintf(cmd.OutOrStdout(), "  %s\n", entry.Summary)
	}
	if entry.HTTP.Method != "" || entry.HTTP.PathTemplate != "" {
		fmt.Fprintf(cmd.OutOrStdout(), "  %s %s\n", entry.HTTP.Method, entry.HTTP.PathTemplate)
	}
}
