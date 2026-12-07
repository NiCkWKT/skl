package main

import (
	"fmt"
	"os"

	"github.com/nickwkt/skl/config"
	"github.com/spf13/cobra"
)

type appOptions struct {
	configPath string
}

func (o *appOptions) resolvedConfigPath() (string, error) {
	if o.configPath != "" {
		return config.ExpandPath(o.configPath)
	}
	return config.DefaultPath()
}

func newRootCmd() *cobra.Command {
	opts := &appOptions{}

	root := &cobra.Command{
		Use:           "skl",
		Short:         "Minimalist skill symlink manager for multiple Coding Agents",
		SilenceUsage:  true,
		SilenceErrors: true,
	}

	root.PersistentFlags().StringVar(&opts.configPath, "config", "", "path to config.toml (default ~/.config/skl/config.toml)")

	root.AddCommand(
		newInitCmd(opts),
		newTidyCmd(opts),
		newPickCmd(opts),
		newSyncCmd(opts),
	)

	return root
}

func main() {
	if err := newRootCmd().Execute(); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}
