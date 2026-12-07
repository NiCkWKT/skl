package main

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nickwkt/skl/config"
	"github.com/nickwkt/skl/linker"
	"github.com/nickwkt/skl/manifest"
	"github.com/nickwkt/skl/tui"
	"github.com/nickwkt/skl/vault"
	"github.com/spf13/cobra"
)

func newPickCmd(opts *appOptions) *cobra.Command {
	var targetFlag string
	var localFlag bool

	cmd := &cobra.Command{
		Use:   "pick",
		Short: "Interactively select skills to mount into an agent or local project",
		RunE: func(cmd *cobra.Command, args []string) error {
			if !isTerminal(os.Stdout) {
				return errors.New("skl pick requires an interactive terminal (TTY)")
			}
			cwd, err := os.Getwd()
			if err != nil {
				return fmt.Errorf("getting working directory: %w", err)
			}
			return runPick(cmd.OutOrStdout(), opts, cwd, targetFlag, localFlag, tui.Run)
		},
	}
	cmd.Flags().StringVar(&targetFlag, "target", "", "target name to edit directly (e.g. claude, agents)")
	cmd.Flags().BoolVar(&localFlag, "local", false, "mount skills into current project (.agents/skills or .claude/skills)")
	return cmd
}

type pickerRunner func(tui.Options) (tui.Result, error)

func runPick(out io.Writer, opts *appOptions, cwd, targetFlag string, localMode bool, runUI pickerRunner) error {
	cfgPath, err := opts.resolvedConfigPath()
	if err != nil {
		return err
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return fmt.Errorf("loading config (run 'skl init' first): %w", err)
	}

	vaultPath, err := cfg.ResolvedVaultPath()
	if err != nil {
		return err
	}
	v, err := vault.Open(vaultPath)
	if err != nil {
		return err
	}

	skills, err := v.ListSkills()
	if err != nil {
		return err
	}
	if len(skills) == 0 {
		fmt.Fprintf(out, "Vault %s has no skills yet. Run 'skl tidy' first.\n", v.Root)
		return nil
	}

	var m *manifest.Manifest
	if !localMode {
		m, err = manifest.Load(v.ManifestPath())
		if err != nil {
			return err
		}
	}

	targetOptions, err := buildTargetOptions(cfg, v, m, cwd, targetFlag, localMode)
	if err != nil {
		return err
	}

	res, err := runUI(tui.Options{
		Targets:          targetOptions,
		Skills:           skills,
		SkipTargetSelect: targetFlag != "" || len(targetOptions) == 1,
	})
	if err != nil {
		return err
	}
	if !res.Confirmed {
		fmt.Fprintln(out, "Cancelled.")
		return nil
	}

	return applyPickResult(out, v, m, cwd, localMode, res)
}

func buildTargetOptions(cfg *config.Config, v *vault.Vault, m *manifest.Manifest, cwd, targetFlag string, localMode bool) ([]tui.TargetOption, error) {
	if localMode {
		projectRoot := cwd
		if gitRoot, _, found, err := linker.FindGitRoot(cwd); err == nil && found {
			projectRoot = gitRoot
		}
		allLocal := []tui.TargetOption{
			{
				Name:        "agents",
				Path:        filepath.Join(projectRoot, ".agents", "skills"),
				Preselected: scanMountedVaultEntries(filepath.Join(projectRoot, ".agents", "skills"), v),
			},
			{
				Name:        "claude",
				Path:        filepath.Join(projectRoot, ".claude", "skills"),
				Preselected: scanMountedVaultEntries(filepath.Join(projectRoot, ".claude", "skills"), v),
			},
		}
		if targetFlag == "" {
			return allLocal, nil
		}
		for _, opt := range allLocal {
			if opt.Name == targetFlag {
				return []tui.TargetOption{opt}, nil
			}
		}
		return nil, fmt.Errorf("unknown --local target %q (supported: agents, claude)", targetFlag)
	}

	if targetFlag != "" {
		targetDir, err := cfg.ResolvedTargetPath(targetFlag)
		if err != nil {
			return nil, err
		}
		pre, err := m.Targets[targetFlag].ResolvedEntries()
		if err != nil {
			return nil, fmt.Errorf("target %q: %w", targetFlag, err)
		}
		return []tui.TargetOption{{
			Name:        targetFlag,
			Path:        targetDir,
			Preselected: pre,
		}}, nil
	}

	var opts []tui.TargetOption
	for _, name := range slices.Sorted(maps.Keys(cfg.Targets)) {
		targetDir, err := cfg.ResolvedTargetPath(name)
		if err != nil {
			return nil, err
		}
		pre, err := m.Targets[name].ResolvedEntries()
		if err != nil {
			return nil, fmt.Errorf("target %q: %w", name, err)
		}
		opts = append(opts, tui.TargetOption{
			Name:        name,
			Path:        targetDir,
			Preselected: pre,
		})
	}
	if len(opts) == 0 {
		return nil, errors.New("no targets configured in config.toml")
	}
	return opts, nil
}

func applyPickResult(out io.Writer, v *vault.Vault, m *manifest.Manifest, cwd string, localMode bool, res tui.Result) error {
	mounts := make([]linker.Mount, 0, len(res.Entries))
	linkNames := make([]string, 0, len(res.Entries))
	for _, e := range res.Entries {
		mounts = append(mounts, linker.Mount{
			LinkName:   e.LinkName,
			TargetPath: v.SkillPath(e.SkillRef),
		})
		linkNames = append(linkNames, e.LinkName)
	}

	rep, err := linker.Reconcile(res.Target.Path, v.Root, mounts)
	if err != nil {
		return fmt.Errorf("reconciling %s: %w", res.Target.Name, err)
	}
	printReconcileSummary(out, res.Target.Name, rep)

	if localMode {
		updated, err := linker.SyncGitExclude(cwd, res.Target.Path, linkNames)
		if err != nil {
			return fmt.Errorf("updating .git/info/exclude: %w", err)
		}
		if updated {
			fmt.Fprintln(out, "Updated .git/info/exclude")
		} else {
			fmt.Fprintln(out, "Note: not inside a Git repository; skipped .git/info/exclude")
		}
		return nil
	}

	if err := m.SetTarget(res.Target.Name, res.Entries); err != nil {
		return err
	}
	if err := manifest.Save(v.ManifestPath(), m); err != nil {
		return err
	}
	fmt.Fprintf(out, "Updated %s\n", v.ManifestPath())
	return nil
}

// scanMountedVaultEntries inspects an existing local skills directory and returns
// manifest entries for symlinks pointing inside the vault.
func scanMountedVaultEntries(dir string, v *vault.Vault) []manifest.Entry {
	dirEntries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}

	canonVault := v.Root
	if evaled, err := filepath.EvalSymlinks(v.Root); err == nil {
		canonVault = evaled
	}

	var mounted []manifest.Entry
	for _, de := range dirEntries {
		linkPath := filepath.Join(dir, de.Name())
		info, err := os.Lstat(linkPath)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			continue
		}
		resolved, err := filepath.EvalSymlinks(linkPath)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(canonVault, resolved)
		if err != nil || strings.HasPrefix(rel, "..") {
			continue
		}
		ref := filepath.ToSlash(rel)
		if _, _, err := manifest.ParseSkillRef(ref); err != nil {
			continue
		}
		mounted = append(mounted, manifest.Entry{
			SkillRef: ref,
			LinkName: de.Name(),
		})
	}
	return mounted
}

func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}
