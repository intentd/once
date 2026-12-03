// Package cli is once's command line: one file per command.
package cli

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"
)

// binary is the program's name, as it prints it.
const binary = "once"

// ExitError ends the program with Code, and no message of its own: `once
// run` exits with its command's code.
type ExitError struct{ Code int }

func (e *ExitError) Error() string { return fmt.Sprintf("exit status %d", e.Code) }

// Exit codes once uses for itself; otherwise `once run` exits with its
// command's own.
const (
	exitFailed = 1  // a command failed doing its work
	exitUsage  = 2  // how once was called: an unknown command, a wrong argument or flag
	exitOnce   = 70 // once couldn't be reached, or answered with an error
)

// Command is the once command: serve, run and version.
func Command() *cobra.Command {
	cmd := &cobra.Command{
		Use:           binary,
		Short:         "Run it once, however many replicas start",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	cmd.AddCommand(runCmd(), copyCmd(), serveCmd(), versionCmd())
	for _, c := range cmd.Commands() {
		markFailures(c)
	}
	return cmd
}

// failure is an error a command returned while doing its work: exit code 1.
// Any error that isn't one, an ExitError or a usageError came from cobra
// reading the command line, so it is a usage mistake.
type failure struct{ error }

func (f *failure) Unwrap() error { return f.error }

// markFailures wraps c's RunE so the errors it returns are failures.
func markFailures(c *cobra.Command) {
	run := c.RunE
	if run == nil {
		return
	}
	c.RunE = func(cmd *cobra.Command, args []string) error {
		err := run(cmd, args)
		var exit *ExitError
		var usage *usageError
		if err == nil || errors.As(err, &exit) || errors.As(err, &usage) {
			return err
		}
		return &failure{err}
	}
}

// ExitCode is the code an error from Command ends the program with: the
// task's own for `once run`, 1 when a command failed, 2 for a usage mistake.
func ExitCode(err error) int {
	var exit *ExitError
	var usage *usageError
	var failed *failure
	switch {
	case errors.As(err, &exit):
		return exit.Code
	case errors.As(err, &usage):
		return exitUsage
	case errors.As(err, &failed):
		return exitFailed
	}
	return exitUsage
}
