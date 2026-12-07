package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nickwkt/skl/config"
	"github.com/nickwkt/skl/manifest"
	"github.com/nickwkt/skl/vault"
	"github.com/spf13/cobra"
)

const defaultVaultPath = "~/skill-vault"

func newInitCmd(opts *appOptions) *cobra.Command {
	var vaultFlag string

	cmd := &cobra.Command{
		Use:   "init",
		Short: "Initialize vault, manifest.toml, and local skl config",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runInit(cmd.InOrStdin(), cmd.OutOrStdout(), opts, vaultFlag)
		},
	}
	cmd.Flags().StringVar(&vaultFlag, "vault", "", "path to skill vault directory (default ~/skill-vault)")
	return cmd
}

func runInit(in io.Reader, out io.Writer, opts *appOptions, vaultFlag string) error {
	rawVault := strings.TrimSpace(vaultFlag)
	if rawVault == "" {
		fmt.Fprintf(out, "Vault directory [%s]: ", defaultVaultPath)
		reader := bufio.NewReader(in)
		line, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return fmt.Errorf("reading vault path: %w", err)
		}
		rawVault = strings.TrimSpace(line)
		if rawVault == "" {
			rawVault = defaultVaultPath
		}
	}

	expandedVault, err := config.ExpandPath(rawVault)
	if err != nil {
		return fmt.Errorf("expanding vault path: %w", err)
	}

	v, err := vault.Init(expandedVault)
	if err != nil {
		return err
	}

	manifestPath := v.ManifestPath()
	if _, err := os.Stat(manifestPath); errors.Is(err, os.ErrNotExist) {
		if err := manifest.Save(manifestPath, manifest.New()); err != nil {
			return err
		}
		fmt.Fprintf(out, "Created %s\n", manifestPath)
	} else if err == nil {
		fmt.Fprintf(out, "Using existing %s\n", manifestPath)
	} else {
		return fmt.Errorf("checking %s: %w", manifestPath, err)
	}

	cfgPath, err := opts.resolvedConfigPath()
	if err != nil {
		return err
	}

	targets := config.DefaultTargets()
	if existingCfg, loadErr := config.Load(cfgPath); loadErr == nil {
		maps.Copy(targets, existingCfg.Targets)
	}

	savedVaultPath := rawVault
	if rawVault != "~" && !strings.HasPrefix(rawVault, "~/") && !filepath.IsAbs(rawVault) {
		savedVaultPath = v.Root
	}

	cfg := &config.Config{
		Version:   config.CurrentVersion,
		VaultPath: savedVaultPath,
		Targets:   targets,
	}
	if err := config.Save(cfgPath, cfg); err != nil {
		return err
	}
	fmt.Fprintf(out, "Saved config to %s\n", cfgPath)

	fmt.Fprintln(out, "\nDetected agent targets:")
	for _, name := range slices.Sorted(maps.Keys(targets)) {
		exists, err := config.ParentExists(targets[name])
		status := "not installed (will skip on sync)"
		if err == nil && exists {
			status = "detected"
		}
		fmt.Fprintf(out, "  %-8s %-22s [%s]\n", name, targets[name], status)
	}
	return nil
}
