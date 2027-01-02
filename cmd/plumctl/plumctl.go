package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

var (
	rootCommand = &cobra.Command{
		Use:   "plumctl",
		Short: "plumctl controls a remote GoPlum instance",
		PersistentPreRun: func(cmd *cobra.Command, _ []string) {
			// The arguments have been checked by now, so showing the usage won't help with any errors.
			cmd.SilenceUsage = true
		},
	}
)

func main() {
	if rootCommand.Execute() != nil {
		os.Exit(1) // Cobra has already printed the error
	}
}

func bailf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "Error: "+format+"\n", args...)
	os.Exit(1)
}
