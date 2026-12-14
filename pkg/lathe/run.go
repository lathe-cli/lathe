package lathe

import (
	"context"
	"io"
	"os"
	"os/signal"

	"github.com/spf13/cobra"

	"github.com/lathe-cli/lathe/pkg/config"
	"github.com/lathe-cli/lathe/pkg/runtime"
)

// RunOptions configures the standard entrypoint for a generated Lathe CLI.
type RunOptions struct {
	// Manifest is the embedded cli.yaml content.
	Manifest []byte

	// Mount attaches generated module commands to the root command.
	Mount func(*cobra.Command) error

	// Version, Commit, and Date are build-time values shown by the version command.
	Version string
	Commit  string
	Date    string
}

// Run executes a generated Lathe CLI and returns the process exit code.
func Run(opts RunOptions) int {
	return run(opts, os.Args[1:], os.Stdout, os.Stderr)
}

func run(opts RunOptions, args []string, stdout, stderr io.Writer) int {
	defaultOutput, _ := defaultOutputFormat(nil)
	format := runtime.ErrorOutputFormatWithDefault(args, defaultOutput)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	releaseInterruptOnCancel(ctx, stop)
	m, err := config.Load(opts.Manifest)
	if err != nil {
		if ctx.Err() != nil {
			return runtime.FormatError(ctx.Err(), format, stderr)
		}
		err = runtime.NewError(runtime.CodeGeneral, runtime.ExitGeneral, "invalid CLI configuration", "fix cli.yaml and retry", err)
		return runtime.FormatError(err, format, stderr)
	}

	defaultOutput, _ = defaultOutputFormat(m)
	format = runtime.ErrorOutputFormatWithDefault(args, defaultOutput)
	setVersionInfo(opts)

	root := NewApp(m)
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)
	root.SetContext(ctx)

	if opts.Mount != nil {
		if err := opts.Mount(root); err != nil {
			if ctx.Err() != nil {
				return runtime.FormatError(ctx.Err(), format, stderr)
			}
			if cause, ok := err.(registrationError); ok {
				problem := runtime.NewError(runtime.CodeGeneral, runtime.ExitGeneral, "custom command registration failed", "fix the command registration and rebuild the CLI", cause)
				problem.Detail = cause.Error()
				return runtime.FormatError(problem, format, stderr)
			}
			err = runtime.NewError(runtime.CodeGeneral, runtime.ExitGeneral, "generated CLI failed to start", "re-run code generation and rebuild the CLI", err)
			return runtime.FormatError(err, format, stderr)
		}
	}

	return runtime.ExecuteArgs(root, args)
}

// releaseInterruptOnCancel calls stop as soon as ctx is done. The first
// interrupt only cancels ctx; releasing the signal handler right away restores
// the default interrupt behavior, so a second Ctrl-C terminates the process
// even when a blocking operation does not observe the cancellation.
func releaseInterruptOnCancel(ctx context.Context, stop context.CancelFunc) {
	go func() {
		<-ctx.Done()
		stop()
	}()
}

func setVersionInfo(opts RunOptions) {
	if opts.Version != "" {
		Version = opts.Version
	}
	if opts.Commit != "" {
		Commit = opts.Commit
	}
	if opts.Date != "" {
		Date = opts.Date
	}
}

type registrationError struct{ error }

func WithCommands(mount func(*cobra.Command) error, commands ...runtime.CustomCommand) func(*cobra.Command) error {
	return func(root *cobra.Command) error {
		if mount != nil {
			if err := mount(root); err != nil {
				return err
			}
		}
		for _, command := range commands {
			if err := runtime.RegisterCustom(root, command); err != nil {
				return registrationError{err}
			}
		}
		return nil
	}
}
