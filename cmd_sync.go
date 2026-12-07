package main

import (
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"

	"github.com/nickwkt/skl/config"
	"github.com/nickwkt/skl/linker"
	"github.com/nickwkt/skl/manifest"
	"github.com/spf13/cobra"
)

func newSyncCmd(opts *appOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "sync",
		Short: "Reconcile all global agent target symlinks from manifest.toml",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runSync(cmd.OutOrStdout(), opts)
		},
	}
}

func runSync(out io.Writer, opts *appOptions) error {
	cfgPath, cfg, v, err := openWorkspace(opts)
	if err != nil {
		return err
	}

	m, err := manifest.Load(v.ManifestPath())
	if err != nil {
		return err
	}

	reconciled := make(map[string]bool, len(m.Targets))

	for _, name := range slices.Sorted(maps.Keys(m.Targets)) {
		if _, ok := cfg.Targets[name]; !ok {
			fmt.Fprintf(out, "skip %-8s (not configured in %s)\n", name, cfgPath)
			continue
		}

		targetDir, err := cfg.ResolvedTargetPath(name)
		if err != nil {
			return err
		}

		parentOK, err := config.ParentExists(targetDir)
		if err != nil {
			return fmt.Errorf("checking target %q: %w", name, err)
		}
		if !parentOK {
			fmt.Fprintf(out, "skip %-8s (parent directory %s does not exist)\n", name, filepath.Dir(targetDir))
			continue
		}

		entries, err := m.Targets[name].ResolvedEntries()
		if err != nil {
			return fmt.Errorf("target %q: %w", name, err)
		}

		mounts := make([]linker.Mount, 0, len(entries))
		for _, e := range entries {
			mounts = append(mounts, linker.Mount{
				LinkName:   e.LinkName,
				TargetPath: v.SkillPath(e.SkillRef),
			})
		}

		rep, err := linker.Reconcile(targetDir, v.Root, mounts)
		if err != nil {
			return fmt.Errorf("reconciling target %q: %w", name, err)
		}
		reconciled[name] = true

		printReconcileSummary(out, name, rep)
	}

	// Clean dangling symlinks in configured targets not explicitly listed in manifest.
	for _, name := range slices.Sorted(maps.Keys(cfg.Targets)) {
		if reconciled[name] {
			continue
		}
		targetDir, err := cfg.ResolvedTargetPath(name)
		if err != nil {
			return err
		}
		cleaned, err := linker.CleanBroken(targetDir)
		if err != nil {
			return fmt.Errorf("cleaning broken symlinks in %s: %w", name, err)
		}
		if len(cleaned) > 0 {
			fmt.Fprintf(out, "clean %-8s removed %d broken symlink(s): %v\n", name, len(cleaned), cleaned)
		}
	}

	return nil
}

func printReconcileSummary(out io.Writer, targetName string, rep *linker.Report) {
	fmt.Fprintf(out, "sync %-8s +%d ~%d -%d (broken cleaned: %d)\n",
		targetName, len(rep.Created), len(rep.Updated), len(rep.Removed), len(rep.BrokenCleaned))
	for _, w := range rep.Warnings {
		fmt.Fprintf(out, "  warn: %s\n", w)
	}
}
