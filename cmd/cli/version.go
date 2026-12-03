package cli

import (
	"fmt"

	"github.com/spf13/cobra"
)

// The build's version, commit and date, stamped at build time; one not set
// keeps its default:
//
//	go build -ldflags "\
//	  -X github.com/intentd/once/cmd/cli.Version=v0.1.0 \
//	  -X github.com/intentd/once/cmd/cli.Commit=abc1234 \
//	  -X github.com/intentd/once/cmd/cli.Date=2026-12-05T10:00:00Z"
var (
	Version = "dev"
	Commit  = "none"
	Date    = "unknown"
)

func versionCmd() *cobra.Command {
	var verbose, short bool
	cmd := &cobra.Command{
		Use:   "version",
		Short: "Print the version",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) {
			out := cmd.OutOrStdout()
			switch {
			case short:
				fmt.Fprintln(out, Version)
			case verbose:
				fmt.Fprintln(out, binary)
				fmt.Fprintf(out, "%-12s %s\n", "Version:", Version)
				fmt.Fprintf(out, "%-12s %s\n", "Commit:", Commit)
				fmt.Fprintf(out, "%-12s %s\n", "Built:", Date)
			default:
				fmt.Fprintf(out, "%s %s (commit %s, built %s)\n", binary, Version, Commit, Date)
			}
		},
	}
	cmd.Flags().BoolVarP(&verbose, "verbose", "v", false, "show each part on its own line")
	cmd.Flags().BoolVarP(&short, "short", "s", false, "print only the version, for scripts")
	return cmd
}
