package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nickwkt/skl/remote"
	"github.com/nickwkt/skl/vault"
	"github.com/spf13/cobra"
)

func newUpdateCmd(opts *appOptions) *cobra.Command {
	var checkFlag bool
	var forceFlag bool

	cmd := &cobra.Command{
		Use:   "update [<source> | <source>/<skill>]",
		Short: "Check for and apply upstream Git updates to vault skills",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			filter := ""
			if len(args) == 1 {
				filter = args[0]
			}
			return runUpdate(cmd.Context(), cmd.OutOrStdout(), opts, filter, checkFlag, forceFlag, &remote.ExecGit{})
		},
	}

	cmd.Flags().BoolVar(&checkFlag, "check", false, "check for upstream updates and local modifications without modifying files")
	cmd.Flags().BoolVar(&forceFlag, "force", false, "overwrite locally modified skills and allow updating pinned skills")
	return cmd
}

type repoRefKey struct {
	repo string
	ref  string
}

type localSkillStatus struct {
	ref          string
	source       string
	name         string
	entry        vault.LockedSkill
	currentHash  string
	dirty        bool
	missingLocal bool
}

func runUpdate(
	ctx context.Context,
	out io.Writer,
	opts *appOptions,
	filter string,
	checkOnly bool,
	force bool,
	gitRunner remote.GitRunner,
) error {
	_, _, v, err := openWorkspace(opts)
	if err != nil {
		return err
	}

	lf, err := vault.LoadLockFile(v.LockPath())
	if err != nil {
		return err
	}

	selectedRefs, err := filterLockedSkills(lf, filter)
	if err != nil {
		return err
	}
	if len(selectedRefs) == 0 {
		fmt.Fprintln(out, "No remote skills tracked in lock.toml.")
		return nil
	}

	// Filter out pinned entries unless --force, and group remaining entries by (repo, ref).
	groups := make(map[repoRefKey][]string)
	for _, skillRef := range selectedRefs {
		entry := lf.Skills[skillRef]
		if entry.Pinned && !force {
			fmt.Fprintf(out, "skip %-24s (pinned)\n", skillRef)
			continue
		}
		key := repoRefKey{repo: entry.Repo, ref: entry.Ref}
		groups[key] = append(groups[key], skillRef)
	}

	groupKeys := slices.SortedFunc(maps.Keys(groups), func(a, b repoRefKey) int {
		if c := cmp.Compare(a.repo, b.repo); c != 0 {
			return c
		}
		return cmp.Compare(a.ref, b.ref)
	})

	lockChanged := false
	var groupErrs []error

	for _, key := range groupKeys {
		refs := groups[key]
		changed, err := processUpdateGroup(ctx, out, v, lf, key, refs, checkOnly, force, gitRunner)
		if changed {
			lockChanged = true
		}
		if err != nil {
			fmt.Fprintf(out, "error: %s: %v\n", key.repo, err)
			groupErrs = append(groupErrs, fmt.Errorf("%s: %w", key.repo, err))
		}
	}

	if !checkOnly && lockChanged {
		if err := vault.SaveLockFile(v.LockPath(), lf); err != nil {
			groupErrs = append(groupErrs, err)
		}
	}

	return errors.Join(groupErrs...)
}

func filterLockedSkills(lf *vault.LockFile, filter string) ([]string, error) {
	filter = strings.TrimSpace(filter)
	allRefs := slices.Sorted(maps.Keys(lf.Skills))

	if filter == "" {
		return allRefs, nil
	}

	if strings.Contains(filter, "/") {
		if _, _, err := vault.ParseSkillRef(filter); err != nil {
			return nil, err
		}
		if _, ok := lf.Skills[filter]; !ok {
			return nil, fmt.Errorf("skill %q not found in lock.toml", filter)
		}
		return []string{filter}, nil
	}

	if err := vault.ValidateSegment(filter); err != nil {
		return nil, fmt.Errorf("invalid source filter %q: %w", filter, err)
	}
	prefix := filter + "/"
	var matched []string
	for _, ref := range allRefs {
		if strings.HasPrefix(ref, prefix) {
			matched = append(matched, ref)
		}
	}
	if len(matched) == 0 {
		return nil, fmt.Errorf("no remote skills found for source %q in lock.toml", filter)
	}
	return matched, nil
}

func processUpdateGroup(
	ctx context.Context,
	out io.Writer,
	v *vault.Vault,
	lf *vault.LockFile,
	key repoRefKey,
	refs []string,
	checkOnly bool,
	force bool,
	gitRunner remote.GitRunner,
) (lockChanged bool, err error) {
	remoteSHA, err := gitRunner.LSRemote(ctx, key.repo, key.ref)
	if err != nil {
		return false, err
	}

	statuses := make([]localSkillStatus, 0, len(refs))
	needsClone := false

	for _, skillRef := range refs {
		source, name, err := vault.ParseSkillRef(skillRef)
		if err != nil {
			return false, err
		}
		entry := lf.Skills[skillRef]
		st := localSkillStatus{
			ref:    skillRef,
			source: source,
			name:   name,
			entry:  entry,
		}

		skillDir := v.SkillPath(skillRef)
		currentHash, hashErr := vault.HashDir(skillDir)
		if hashErr != nil {
			if errors.Is(hashErr, os.ErrNotExist) {
				st.missingLocal = true
			} else {
				return false, fmt.Errorf("hashing %s: %w", skillRef, hashErr)
			}
		} else {
			st.currentHash = currentHash
			if entry.ContentHash != "" && currentHash != entry.ContentHash {
				st.dirty = true
			}
		}

		upToDate := !st.missingLocal && entry.Commit != "" && entry.Commit == remoteSHA
		if force || (!st.dirty && !upToDate) {
			needsClone = true
		}
		statuses = append(statuses, st)
	}

	// --check mode: report status without cloning or modifying any files.
	if checkOnly {
		for _, st := range statuses {
			note := ""
			if st.dirty {
				note = " [modified locally]"
			} else if st.missingLocal {
				note = " [missing locally]"
			}
			if !st.missingLocal && st.entry.Commit != "" && st.entry.Commit == remoteSHA {
				fmt.Fprintf(out, "up-to-date       %-24s (%s)%s\n", st.ref, shortSHA(remoteSHA), note)
			} else {
				oldShort := cmp.Or(shortSHA(st.entry.Commit), "none")
				fmt.Fprintf(out, "update available %-24s (%s -> %s)%s\n", st.ref, oldShort, shortSHA(remoteSHA), note)
			}
		}
		return false, nil
	}

	// Fast path: skip cloning completely when no entry in the group will be updated.
	if !needsClone {
		for _, st := range statuses {
			if !st.missingLocal && st.entry.Commit != "" && st.entry.Commit == remoteSHA {
				note := ""
				if st.dirty {
					note = " [modified locally]"
				}
				fmt.Fprintf(out, "up-to-date %-24s (%s)%s\n", st.ref, shortSHA(remoteSHA), note)
				continue
			}
			fmt.Fprintf(out, "skip %-24s (modified locally; pass --force to overwrite)\n", st.ref)
		}
		return false, nil
	}

	// Clone once for the entire (repo, ref) group.
	tmpDir, err := os.MkdirTemp("", "skl-update-*")
	if err != nil {
		return false, fmt.Errorf("creating temp update dir: %w", err)
	}
	defer func() {
		_ = os.RemoveAll(tmpDir)
	}()

	cloneDir := filepath.Join(tmpDir, "repo")
	if err := gitRunner.Clone(ctx, key.repo, key.ref, cloneDir); err != nil {
		return false, fmt.Errorf("cloning %s: %w", key.repo, err)
	}
	clonedSHA, err := gitRunner.RevParseHEAD(ctx, cloneDir)
	if err != nil {
		return false, fmt.Errorf("reading cloned commit SHA: %w", err)
	}

	repoName := inferRepoName(key.repo)
	allDiscovered, discoverErr := remote.DiscoverSkills(cloneDir, repoName, "")

	for _, st := range statuses {
		if !force && !st.missingLocal && st.entry.Commit != "" && st.entry.Commit == clonedSHA {
			note := ""
			if st.dirty {
				note = " [modified locally]"
			}
			fmt.Fprintf(out, "up-to-date %-24s (%s)%s\n", st.ref, shortSHA(clonedSHA), note)
			continue
		}
		if st.dirty && !force {
			fmt.Fprintf(out, "skip %-24s (modified locally; pass --force to overwrite)\n", st.ref)
			continue
		}

		resolvedSubpath, upstreamDir, ok, resolveErr := resolveUpstreamSkillDir(out, cloneDir, st, allDiscovered, discoverErr)
		if resolveErr != nil {
			return lockChanged, fmt.Errorf("resolving upstream %s: %w", st.ref, resolveErr)
		}
		if !ok {
			continue
		}

		upstreamHash, err := vault.HashDir(upstreamDir)
		if err != nil {
			return lockChanged, fmt.Errorf("hashing upstream %s: %w", st.ref, err)
		}

		if !st.missingLocal && upstreamHash == st.currentHash {
			updated := st.entry
			updated.Commit = clonedSHA
			updated.Subpath = resolvedSubpath
			updated.ContentHash = upstreamHash
			lf.Skills[st.ref] = updated
			lockChanged = true
			fmt.Fprintf(out, "up-to-date %-24s (%s)\n", st.ref, shortSHA(clonedSHA))
			continue
		}

		res, err := v.InstallDir(upstreamDir, st.source, st.name, func(string) (bool, error) {
			return true, nil
		})
		if err != nil {
			return lockChanged, fmt.Errorf("updating %s: %w", st.ref, err)
		}

		newHash, err := vault.HashDir(res.Skill.Path)
		if err != nil {
			return lockChanged, fmt.Errorf("hashing updated %s: %w", st.ref, err)
		}

		oldShort := cmp.Or(shortSHA(st.entry.Commit), "none")
		updated := st.entry
		updated.Commit = clonedSHA
		updated.Subpath = resolvedSubpath
		updated.ContentHash = newHash
		lf.Skills[st.ref] = updated
		lockChanged = true

		fmt.Fprintf(out, "updated    %-24s (%s -> %s)\n", st.ref, oldShort, shortSHA(clonedSHA))
	}

	// Print a one-line summary hint if the cloned repo contains untracked skills.
	if discoverErr == nil && len(allDiscovered) > 0 {
		printNewUpstreamSkillsHint(out, lf, key.repo, allDiscovered)
	}

	return lockChanged, nil
}

func resolveUpstreamSkillDir(
	out io.Writer,
	cloneDir string,
	st localSkillStatus,
	allDiscovered []remote.DiscoveredSkill,
	discoverErr error,
) (subpath, dir string, ok bool, err error) {
	if st.entry.Subpath != "" {
		target, resolveErr := remote.ResolveSubpath(cloneDir, st.entry.Subpath)
		if resolveErr != nil {
			if errors.Is(resolveErr, os.ErrNotExist) {
				fmt.Fprintf(out, "warn: %s: upstream skill missing at %q, keeping local copy\n", st.ref, st.entry.Subpath)
				return "", "", false, nil
			}
			return "", "", false, resolveErr
		}
		return st.entry.Subpath, target, true, nil
	}

	// Backfilled legacy entry with empty subpath: match by <skill> name in discovered skills.
	if discoverErr != nil {
		fmt.Fprintf(out, "warn: %s: upstream skill missing, keeping local copy\n", st.ref)
		return "", "", false, nil
	}
	var matches []remote.DiscoveredSkill
	for _, d := range allDiscovered {
		if d.Name == st.name {
			matches = append(matches, d)
		}
	}
	switch len(matches) {
	case 0:
		fmt.Fprintf(out, "warn: %s: upstream skill missing, keeping local copy\n", st.ref)
		return "", "", false, nil
	case 1:
		return matches[0].Subpath, matches[0].Dir, true, nil
	default:
		fmt.Fprintf(out, "warn: %s: ambiguous upstream subpath (%d matches), skipping\n", st.ref, len(matches))
		return "", "", false, nil
	}
}

func printNewUpstreamSkillsHint(out io.Writer, lf *vault.LockFile, repo string, allDiscovered []remote.DiscoveredSkill) {
	trackedSubpaths := make(map[string]bool)
	trackedBackfillNames := make(map[string]bool)
	for ref, entry := range lf.Skills {
		if !remote.SameRepo(entry.Repo, repo) {
			continue
		}
		if entry.Subpath != "" {
			trackedSubpaths[entry.Subpath] = true
		} else if _, name, err := vault.ParseSkillRef(ref); err == nil {
			trackedBackfillNames[name] = true
		}
	}

	var newNames []string
	for _, d := range allDiscovered {
		if !trackedSubpaths[d.Subpath] && !trackedBackfillNames[d.Name] {
			newNames = append(newNames, d.Name)
		}
	}
	if len(newNames) == 0 {
		return
	}
	slices.Sort(newNames)
	fmt.Fprintf(out, "note: %d new skill(s) available in %s: %s (run 'skl add %s' to install)\n",
		len(newNames), repo, strings.Join(newNames, ", "), repo)
}

func inferRepoName(repoURL string) string {
	if spec, err := remote.ParseSource(repoURL, ""); err == nil && spec.RepoName != "" {
		return spec.RepoName
	}
	trimmed := strings.TrimRight(strings.TrimSpace(repoURL), "/")
	trimmed = strings.TrimSuffix(trimmed, ".git")
	if idx := strings.LastIndexAny(trimmed, "/:"); idx != -1 {
		return trimmed[idx+1:]
	}
	return trimmed
}
