package main

import (
	"fmt"
	"os"

	"github.com/nickwkt/skl/config"
	"github.com/nickwkt/skl/vault"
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

func openWorkspace(opts *appOptions) (cfgPath string, cfg *config.Config, v *vault.Vault, err error) {
	cfgPath, err = opts.resolvedConfigPath()
	if err != nil {
		return "", nil, nil, err
	}
	cfg, err = config.Load(cfgPath)
	if err != nil {
		return "", nil, nil, fmt.Errorf("loading config (run 'skl init' first): %w", err)
	}
	vaultPath, err := cfg.ResolvedVaultPath()
	if err != nil {
		return "", nil, nil, err
	}
	v, err = vault.Open(vaultPath)
	if err != nil {
		return "", nil, nil, err
	}
	return cfgPath, cfg, v, nil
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
		newAddCmd(opts),
		newUpdateCmd(opts),
		newRmCmd(opts),
	)

	return root
}

func main() {
	if err := newRootCmd().Execute(); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}
