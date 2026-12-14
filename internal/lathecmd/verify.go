package lathecmd

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/lathe-cli/lathe/internal/searchcheck"
)

func runVerify(args []string, stdout, stderr io.Writer) error {
	const usage = "lathe verify search --cli <binary> --cases <file> [--baseline <binary>]"
	if len(args) == 0 {
		return errors.New("expected a verification type, use " + usage)
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Fprintln(stderr, "Usage:", usage)
		return flag.ErrHelp
	case "search":
	default:
		return fmt.Errorf("unknown verification type %q", args[0])
	}
	fs := flag.NewFlagSet("lathe verify search", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage:", usage)
		fmt.Fprintln(stderr, "Check the rank of each expected command. Any failed case exits with status 1.")
		fs.PrintDefaults()
	}
	cli := fs.String("cli", "", "path to the CLI to verify")
	casesPath := fs.String("cases", "", "YAML or JSON file with query, expected_command and max_rank for each case")
	var baseline string
	fs.Func("baseline", "path to a previous CLI build (also fail on any rank drop)", func(value string) error {
		if value == "" {
			return errors.New("expected a binary path")
		}
		baseline = value
		return nil
	})
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 || *cli == "" || *casesPath == "" {
		return errors.New("expected " + usage)
	}
	cases, err := searchcheck.Load(*casesPath)
	if err != nil {
		return err
	}
	report, err := searchcheck.Run(context.Background(), cases, *cli, baseline)
	if err != nil {
		return err
	}
	if err := report.WriteText(stdout); err != nil {
		return err
	}
	if report.Failed > 0 {
		return errors.New("search verification failed")
	}
	return nil
}
