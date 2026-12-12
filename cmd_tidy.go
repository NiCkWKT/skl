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
	"github.com/nickwkt/skl/linker"
	"github.com/nickwkt/skl/manifest"
	"github.com/nickwkt/skl/vault"
	"github.com/spf13/cobra"
)

func newTidyCmd(opts *appOptions) *cobra.Command {
	var fromFlag string

	cmd := &cobra.Command{
		Use:   "tidy",
		Short: "Migrate local skill directories into the vault and flatten symlinks",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runTidy(cmd.InOrStdin(), cmd.OutOrStdout(), opts, fromFlag)
		},
	}
	cmd.Flags().StringVar(&fromFlag, "from", "", "directory or logical target name to scan (default: agents)")
	return cmd
}

func runTidy(in io.Reader, out io.Writer, opts *appOptions, fromFlag string) (retErr error) {
	_, cfg, v, err := openWorkspace(opts)
	if err != nil {
		return err
	}

	m, err := manifest.Load(v.ManifestPath())
	if err != nil {
		return err
	}

	lf, err := vault.LoadLockFile(v.LockPath())
	if err != nil {
		return err
	}

	resolvedTargets, err := cfg.ResolvedTargets()
	if err != nil {
		return err
	}

	scanTargetName, scanDir, err := resolveTidyScanDir(resolvedTargets, fromFlag)
	if err != nil {
		return err
	}

	// Load .skill-lock.json from ~/.agents/.skill-lock.json (or parent of agents target).
	lockPath := resolveSkillLockPath(resolvedTargets, scanDir)
	lock, err := vault.LoadLock(lockPath)
	if err != nil {
		fmt.Fprintf(out, "warn: could not parse %s (%v); defaulting unknown sources to %q\n", lockPath, err, vault.DefaultLocalSource)
		lock = &vault.SkillLock{Skills: make(map[string]vault.LockEntry)}
	}

	reader := bufio.NewReader(in)
	confirmOverwrite := func(ref string) (bool, error) {
		fmt.Fprintf(out, "Vault already contains %s. Overwrite? [y/N]: ", ref)
		line, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return false, err
		}
		ans := strings.ToLower(strings.TrimSpace(line))
		return ans == "y" || ans == "yes", nil
	}

	migratedCount := 0
	flattenedCount := 0
	backfilledCount := 0
	lockChanged := false
	defer func() {
		if !lockChanged {
			return
		}
		if saveErr := vault.SaveLockFile(v.LockPath(), lf); saveErr != nil {
			retErr = errors.Join(retErr, saveErr)
		}
	}()

	entries, err := os.ReadDir(scanDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("reading scan directory %s: %w", scanDir, err)
	}

	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		fullPath := filepath.Join(scanDir, name)

		info, err := os.Lstat(fullPath)
		if err != nil {
			return fmt.Errorf("lstat %s: %w", fullPath, err)
		}
		// Only migrate real (non-symlink) directories containing SKILL.md.
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			continue
		}
		if !vault.IsSkillDir(fullPath) {
			continue
		}

		source := lock.InferSource(name, v)
		res, err := v.Migrate(fullPath, source, name, confirmOverwrite)
		if err != nil {
			return fmt.Errorf("migrating %s: %w", name, err)
		}
		if res.Skipped {
			fmt.Fprintf(out, "skip %-20s (already exists at %s)\n", name, res.Skill.Ref)
			continue
		}

		// Replace original location with 1-hop absolute symlink to Vault.
		if err := os.Symlink(res.Skill.Path, fullPath); err != nil {
			return fmt.Errorf("creating symlink %s -> %s: %w", fullPath, res.Skill.Path, err)
		}

		if scanTargetName != "" {
			if err := m.AddSkill(scanTargetName, res.Skill.Ref, ""); err != nil {
				fmt.Fprintf(out, "  warn: could not update manifest for %s/%s: %v\n", scanTargetName, res.Skill.Ref, err)
			}
		}

		// Flatten any two-hop symlinks in other known agent target directories.
		otherTargets := make(map[string]string, len(resolvedTargets))
		for tName, tDir := range resolvedTargets {
			if tName == scanTargetName {
				continue
			}
			otherTargets[tName] = tDir
		}
		flattened, err := linker.FlattenSymlinks(otherTargets, fullPath, res.Skill.Path)
		if err != nil {
			// Save manifest progress so already-migrated skills are not orphaned before returning.
			_ = manifest.Save(v.ManifestPath(), m)
			return fmt.Errorf("flattening symlinks for %s: %w", name, err)
		}
		for _, fl := range flattened {
			alias := ""
			if fl.LinkName != name {
				alias = fl.LinkName
			}
			if err := m.AddSkill(fl.TargetName, res.Skill.Ref, alias); err != nil {
				fmt.Fprintf(out, "  warn: could not update manifest for %s/%s: %v\n", fl.TargetName, res.Skill.Ref, err)
			}
			flattenedCount++
		}

		if err := manifest.Save(v.ManifestPath(), m); err != nil {
			return err
		}

		// Record remote upstream metadata in lock.toml when .skill-lock.json provides a valid repo URL.
		if res.Skill.Source != vault.DefaultLocalSource {
			if repoURL := lock.InferRepoURL(name); repoURL != "" {
				contentHash, hashErr := vault.HashDir(res.Skill.Path)
				if hashErr != nil {
					return fmt.Errorf("hashing migrated skill %s: %w", res.Skill.Ref, hashErr)
				}
				lf.Skills[res.Skill.Ref] = vault.LockedSkill{
					Repo:        repoURL,
					ContentHash: contentHash,
				}
				lockChanged = true
			}
		}

		extra := ""
		if res.StrippedGit {
			extra = " (stripped nested .git)"
		}
		if res.Overwritten {
			extra += " (overwritten)"
		}
		fmt.Fprintf(out, "tidy %-20s -> %s%s\n", name, res.Skill.Ref, extra)
		if len(flattened) > 0 {
			names := make([]string, 0, len(flattened))
			for _, fl := range flattened {
				names = append(names, fl.TargetName)
			}
			fmt.Fprintf(out, "  flattened 1-hop links in: %s\n", strings.Join(names, ", "))
		}
		migratedCount++
	}

	if err := manifest.Save(v.ManifestPath(), m); err != nil {
		return err
	}

	// Backfill lock.toml for existing non-local vault skills present in .skill-lock.json.
	vaultSkills, err := v.ListSkills()
	if err != nil {
		return err
	}
	for _, sk := range vaultSkills {
		if sk.Source == vault.DefaultLocalSource {
			continue
		}
		if _, exists := lf.Skills[sk.Ref]; exists {
			continue
		}
		if !lock.MatchesSource(sk.Name, sk.Source) {
			continue
		}
		repoURL := lock.InferRepoURL(sk.Name)
		if repoURL == "" {
			continue
		}
		contentHash, err := vault.HashDir(sk.Path)
		if err != nil {
			return fmt.Errorf("hashing vault skill %s: %w", sk.Ref, err)
		}
		lf.Skills[sk.Ref] = vault.LockedSkill{
			Repo:        repoURL,
			ContentHash: contentHash,
		}
		lockChanged = true
		backfilledCount++
		fmt.Fprintf(out, "lock %-20s -> %s (backfilled)\n", sk.Ref, repoURL)
	}

	if lockChanged {
		if err := vault.SaveLockFile(v.LockPath(), lf); err != nil {
			lockChanged = false
			return err
		}
		lockChanged = false
	}

	// Clean all dangling symlinks across all known agent targets.
	totalBroken := 0
	for _, tName := range slices.Sorted(maps.Keys(resolvedTargets)) {
		cleaned, err := linker.CleanBroken(resolvedTargets[tName])
		if err != nil {
			return fmt.Errorf("cleaning broken symlinks in %s: %w", tName, err)
		}
		if len(cleaned) > 0 {
			totalBroken += len(cleaned)
			fmt.Fprintf(out, "clean %-8s removed %d broken symlink(s): %v\n", tName, len(cleaned), cleaned)
		}
	}

	fmt.Fprintf(out, "\nSummary: %d migrated, %d flattened, %d backfilled into lock.toml, %d broken symlink(s) cleaned.\n",
		migratedCount, flattenedCount, backfilledCount, totalBroken)
	return nil
}

func resolveTidyScanDir(resolvedTargets map[string]string, fromFlag string) (targetName, dir string, err error) {
	if fromFlag == "" {
		if d, ok := resolvedTargets["agents"]; ok {
			return "agents", d, nil
		}
		return "", "", errors.New("default target \"agents\" not found in config.toml; pass --from <dir>")
	}
	if d, ok := resolvedTargets[fromFlag]; ok {
		return fromFlag, d, nil
	}
	expanded, err := config.ExpandPath(fromFlag)
	if err != nil {
		return "", "", err
	}
	abs, err := filepath.Abs(expanded)
	if err != nil {
		return "", "", err
	}
	// Check if custom path matches a known target directory.
	for name, tDir := range resolvedTargets {
		if filepath.Clean(tDir) == filepath.Clean(abs) {
			return name, abs, nil
		}
	}
	return "", abs, nil
}

func resolveSkillLockPath(resolvedTargets map[string]string, scanDir string) string {
	if agentsDir, ok := resolvedTargets["agents"]; ok {
		return filepath.Join(filepath.Dir(agentsDir), ".skill-lock.json")
	}
	return filepath.Join(filepath.Dir(scanDir), ".skill-lock.json")
}
