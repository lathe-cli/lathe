package lathe

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lathe-cli/lathe/internal/auth"
	"github.com/lathe-cli/lathe/pkg/config"
	"github.com/lathe-cli/lathe/pkg/runtime"
)

const (
	authGroupID     = "auth"
	metaCommandName = "__lathe"
)

func NewApp(m *config.Manifest) *cobra.Command {
	if m == nil {
		panic("lathe: NewApp requires a non-nil manifest")
	}
	config.Bind(m)
	defaultOutput, invalidOutputEnv := defaultOutputFormat(m)

	cmd := &cobra.Command{
		Use:     m.CLI.Name,
		Short:   m.CLI.Short,
		Long:    agentHint(m.CLI.Name, m.CLI.Short),
		Version: versionInfo(),
		Args:    runtime.UsageSubcommands,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			cmd.SetContext(runtime.WithAccessSession(cmd.Context()))
			if cmd.DisableFlagParsing {
				return nil
			}
			if invalidOutputEnv != "" && !cmd.Root().PersistentFlags().Changed("output") && !runtime.JSONOutputRequested(cmd) {
				return runtime.NewUsageFault(cmd, "$"+invalidOutputEnv+" accepts: table, json, yaml, yml, raw", "pass --output to override the environment")
			}
			format, err := runtime.OutputMode(cmd, true)
			if err != nil {
				return err
			}
			_ = cmd.Root().PersistentFlags().Lookup("output").Value.Set(format)
			return nil
		},
		SilenceUsage: true,
	}
	cmd.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		return runtime.FlagUsageFault(cmd, err)
	})
	cmd.SetVersionTemplate("{{.Use}} {{.Version}}\n")
	cmd.PersistentFlags().String("hostname", "", fmt.Sprintf("Server hostname (overrides $%s)", m.CLI.HostEnv))
	cmd.PersistentFlags().StringP("output", "o", defaultOutput, "Output format: table|json|yaml|raw")
	cmd.PersistentFlags().Bool("insecure", false, "Skip TLS certificate verification for this invocation")
	cmd.PersistentFlags().Bool("debug", false, "Print HTTP request/response details to stderr")
	_ = cmd.PersistentFlags().MarkHidden("insecure")
	_ = cmd.PersistentFlags().MarkHidden("debug")

	cmd.AddGroup(
		&cobra.Group{ID: authGroupID, Title: "Authentication:"},
		&cobra.Group{ID: runtime.ModuleGroupID, Title: "Modules:"},
	)

	authCmd := auth.NewCommand(m)
	authCmd.GroupID = authGroupID
	cmd.AddCommand(authCmd)
	cmd.AddCommand(auth.NewHiddenLoginCommand(m))
	cmd.AddCommand(commandsCmd(m))
	cmd.AddCommand(searchCmd(m))
	cmd.AddCommand(snipCmd(m))
	if m.Update.GitHub != nil {
		cmd.AddCommand(updateCmd(m))
	}
	cmd.AddCommand(metaCmd(m))
	return cmd
}

func metaCmd(m *config.Manifest) *cobra.Command {
	cmd := &cobra.Command{
		Use:    metaCommandName,
		Short:  "Lathe control commands",
		Hidden: true,
		Args:   runtime.UsageSubcommands,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}
	cmd.AddCommand(versionCmd())
	cmd.AddCommand(verifyCmd(m))
	cmd.InitDefaultCompletionCmd()
	rewriteCompletionHelp(cmd, m.CLI.Name)
	return cmd
}

func rewriteCompletionHelp(cmd *cobra.Command, cliName string) {
	oldPath := metaCommandName + " completion"
	newPath := cliName + " " + metaCommandName + " completion"
	for _, child := range cmd.Commands() {
		child.Long = strings.ReplaceAll(child.Long, oldPath, newPath)
		child.Long = strings.ReplaceAll(child.Long, "for "+metaCommandName, "for "+cliName)
		rewriteCompletionHelp(child, cliName)
	}
}

func agentHint(name, short string) string {
	if short == "" {
		short = name
	}
	return fmt.Sprintf(`%s

For agents:
  %s search "<intent>"                  find candidate commands with compact output
  %s commands show <path...> --json      inspect the exact contract for one command
  %s commands --json                    full catalog (large for big CLIs)
  For one command, use search, then commands show.
`, short, name, name, name)
}
