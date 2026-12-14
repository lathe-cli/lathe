package auth

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/lathe-cli/lathe/pkg/config"
	"github.com/lathe-cli/lathe/pkg/runtime"
)

func newUse() *cobra.Command {
	return &cobra.Command{
		Use:   "use <host>",
		Short: "Select the host later commands use by default",
		Long: "Select the host later commands use by default.\n\n" +
			"The selection is recorded against the logged-in host and is always overridden\n" +
			"by --hostname or the host environment variable. Logging out of the selected\n" +
			"host releases it.",
		Args: runtime.UsageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			hostname, err := config.ParseHostname(args[0])
			if err != nil {
				return runtime.InvalidHostname(cmd)
			}
			if err := config.MutateHosts(cmd.Context(), func(hosts *config.Hosts) error {
				if _, ok := hosts.Metadata(hostname); !ok {
					names := hosts.Names()
					if len(names) == 0 {
						return runtime.NewNotAuthenticatedError()
					}
					return runtime.NewUsageFault(cmd, "the host is not logged in", "run `auth login --hostname <host>` before selecting the host")
				}
				hosts.Select(hostname)
				return nil
			}); err != nil {
				return err
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "✓ Now using %s\n", hostname)
			return nil
		},
	}
}
