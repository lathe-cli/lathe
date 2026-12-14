package runtime

import "github.com/spf13/cobra"

type commandOutputError struct {
	err    error
	format string
}

func (e *commandOutputError) Error() string { return e.err.Error() }

func (e *commandOutputError) Unwrap() error { return e.err }

func (e *commandOutputError) ErrorOutputFormat() string { return e.format }

func WithCommandErrorOutput(cmd *cobra.Command, args []string, err error) error {
	if err == nil {
		return nil
	}
	return &commandOutputError{err: err, format: errorOutputFormatForCommand(cmd, args)}
}
