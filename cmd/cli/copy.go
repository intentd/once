package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
)

func copyCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "copy PATH",
		Aliases: []string{"cp"},
		Short:   "Copy this binary to PATH, so another container can run it",
		Long: `Copy the once binary to PATH. once's image has no shell and no cp, so an
init container copies once into a shared volume with this, and the next
init container, running your app's image, runs it from there.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			self, err := os.Executable()
			if err != nil {
				return err
			}
			if err := copyFile(self, args[0]); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s: copied to %s\n", binary, args[0])
			return nil
		},
	}
}

// copyFile copies src to dst, runnable, through a temporary file so a
// failed copy never leaves half a binary.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}
