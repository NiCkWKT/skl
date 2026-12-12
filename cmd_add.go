package main

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nickwkt/skl/config"
	"github.com/nickwkt/skl/manifest"
	"github.com/nickwkt/skl/remote"
	"github.com/nickwkt/skl/tui"
	"github.com/nickwkt/skl/vault"
	"github.com/spf13/cobra"
)

type addOptions struct {
	skills  []string
	all     bool
	ref     string
	pin     bool
	source  string
	targets []string
	force   bool
}

type multiSelectRunner func(tui.MultiSelectOptions) (tui.MultiSelectResult, error)

func newAddCmd(opts *appOptions) *cobra.Command {
	var addOpts addOptions

	cmd := &cobra.Command{
		Use:   "add <source-spec>",
		Short: "Install skills from a Git repository into the vault",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			interactive := isTerminal(os.Stdin) && isTerminal(os.Stdout)
			return runAdd(
				cmd.Context(),
				cmd.InOrStdin(),
				cmd.OutOrStdout(),
				opts,
				args[0],
				addOpts,
				interactive,
				&remote.ExecGit{},
				tui.RunMultiSelect,
			)
		},
	}

	cmd.Flags().StringSliceVar(&addOpts.skills, "skill", nil, "install only specific skill name(s) (repeatable or comma-separated)")
	cmd.Flags().BoolVar(&addOpts.all, "all", false, "install all discovered skills without interactive selection")
	cmd.Flags().StringVar(&addOpts.ref, "ref", "", "Git branch or tag to clone and track (overrides @ref)")
	cmd.Flags().BoolVar(&addOpts.pin, "pin", false, "pin installed skill(s) in lock.toml (skip on 'skl update' unless --force)")
	cmd.Flags().StringVar(&addOpts.source, "source", "", "override inferred <source> directory name in vault")
	cmd.Flags().StringSliceVar(&addOpts.targets, "target", nil, "mount installed skill(s) into global target(s) and update manifest.toml")
	cmd.Flags().BoolVar(&addOpts.force, "force", false, "overwrite existing vault skill(s) without confirmation")
	return cmd
}

func runAdd(
	ctx context.Context,
	in io.Reader,
	out io.Writer,
	appOpts *appOptions,
	sourceSpec string,
	opts addOptions,
	interactive bool,
	gitRunner remote.GitRunner,
	selectUI multiSelectRunner,
) error {
	_, cfg, v, err := openWorkspace(appOpts)
	if err != nil {
		return err
	}

	spec, err := remote.ParseSource(sourceSpec, opts.ref)
	if err != nil {
		return err
	}

	overrideSource := strings.TrimSpace(opts.source)
	if overrideSource != "" {
		if err := vault.ValidateSegment(overrideSource); err != nil {
			return fmt.Errorf("invalid --source %q: %w", overrideSource, err)
		}
	}

	targets, err := normalizeAndValidateTargets(opts.targets, cfg)
	if err != nil {
		return err
	}

	var m *manifest.Manifest
	if len(targets) > 0 {
		m, err = manifest.Load(v.ManifestPath())
		if err != nil {
			return err
		}
	}

	lf, err := vault.LoadLockFile(v.LockPath())
	if err != nil {
		return err
	}

	tmpDir, err := os.MkdirTemp("", "skl-clone-*")
	if err != nil {
		return fmt.Errorf("creating temp clone directory: %w", err)
	}
	defer func() {
		_ = os.RemoveAll(tmpDir)
	}()

	cloneDir := filepath.Join(tmpDir, "repo")
	if err := gitRunner.Clone(ctx, spec.RepoURL, spec.Ref, cloneDir); err != nil {
		return fmt.Errorf("cloning %s: %w", spec.RepoURL, err)
	}
	commitSHA, err := gitRunner.RevParseHEAD(ctx, cloneDir)
	if err != nil {
		return fmt.Errorf("reading cloned commit SHA: %w", err)
	}

	pinned := opts.pin
	if !pinned && spec.Ref != "" {
		detached, err := gitRunner.IsDetachedHEAD(ctx, cloneDir)
		if err != nil {
			return fmt.Errorf("checking whether ref %q is a tag: %w", spec.Ref, err)
		}
		if detached {
			pinned = true
		}
	}

	discovered, err := remote.DiscoverSkills(cloneDir, spec.RepoName, spec.Subpath)
	if err != nil {
		return err
	}

	selected, cancelled, err := selectDiscoveredSkills(v, lf, spec, overrideSource, discovered, opts.skills, opts.all, interactive, selectUI)
	if err != nil {
		return err
	}
	if cancelled || len(selected) == 0 {
		fmt.Fprintln(out, "Cancelled.")
		return nil
	}

	// Guard against duplicate skill names within the same selection batch.
	seenNames := make(map[string]string, len(selected))
	for _, sk := range selected {
		if prevSubpath, dup := seenNames[sk.Name]; dup {
			return fmt.Errorf("multiple selected skills share name %q (%s and %s); install individually with a /tree/ URL", sk.Name, prevSubpath, sk.Subpath)
		}
		seenNames[sk.Name] = sk.Subpath
	}

	reader := bufio.NewReader(in)
	confirmOverwrite := func(ref string) (bool, error) {
		if opts.force {
			return true, nil
		}
		fmt.Fprintf(out, "Overwrite %s? [y/N]: ", ref)
		line, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return false, err
		}
		ans := strings.ToLower(strings.TrimSpace(line))
		return ans == "y" || ans == "yes", nil
	}

	var installedRefs []string
	var installErr error
	for _, sk := range selected {
		source := resolveAddSource(v, lf, spec, overrideSource, sk.Name)
		res, err := v.InstallDir(sk.Dir, source, sk.Name, confirmOverwrite)
		if err != nil {
			installErr = fmt.Errorf("installing %s/%s: %w", source, sk.Name, err)
			break
		}
		if res.Skipped {
			fmt.Fprintf(out, "skip %-24s (already exists)\n", res.Skill.Ref)
			continue
		}

		contentHash, err := vault.HashDir(res.Skill.Path)
		if err != nil {
			installErr = fmt.Errorf("hashing %s: %w", res.Skill.Ref, err)
			break
		}

		lf.Skills[res.Skill.Ref] = vault.LockedSkill{
			Repo:        spec.RepoURL,
			Subpath:     sk.Subpath,
			Ref:         spec.Ref,
			Commit:      commitSHA,
			ContentHash: contentHash,
			Pinned:      pinned,
		}
		installedRefs = append(installedRefs, res.Skill.Ref)

		var notes []string
		if pinned {
			notes = append(notes, "pinned")
		}
		if res.Overwritten {
			notes = append(notes, "overwritten")
		}
		suffix := ""
		if len(notes) > 0 {
			suffix = " [" + strings.Join(notes, ", ") + "]"
		}
		fmt.Fprintf(out, "add  %-24s (%s)%s\n", res.Skill.Ref, shortSHA(commitSHA), suffix)
	}

	if len(installedRefs) > 0 {
		if err := vault.SaveLockFile(v.LockPath(), lf); err != nil {
			return errors.Join(installErr, err)
		}
	}
	if installErr != nil {
		return installErr
	}
	if len(installedRefs) == 0 {
		return nil
	}

	if len(targets) == 0 {
		fmt.Fprintln(out, "Run 'skl pick' to mount.")
		return nil
	}

	return mountAddedSkills(out, cfg, v, m, targets, installedRefs)
}

func selectDiscoveredSkills(
	v *vault.Vault,
	lf *vault.LockFile,
	spec remote.SourceSpec,
	overrideSource string,
	discovered []remote.DiscoveredSkill,
	requested []string,
	installAll bool,
	interactive bool,
	selectUI multiSelectRunner,
) (selected []remote.DiscoveredSkill, cancelled bool, err error) {
	reqNames := cleanStringList(requested)
	if len(reqNames) > 0 {
		byName := make(map[string][]remote.DiscoveredSkill, len(discovered))
		var avail []string
		for _, sk := range discovered {
			byName[sk.Name] = append(byName[sk.Name], sk)
			avail = append(avail, sk.Name)
		}
		for _, name := range reqNames {
			matches := byName[name]
			if len(matches) == 0 {
				return nil, false, fmt.Errorf("skill %q not found in repository (available: %s)", name, strings.Join(avail, ", "))
			}
			if len(matches) > 1 {
				return nil, false, fmt.Errorf("skill name %q is ambiguous across multiple subpaths in repository; specify a /tree/ URL", name)
			}
			selected = append(selected, matches[0])
		}
		return selected, false, nil
	}

	if len(discovered) == 1 || installAll {
		return discovered, false, nil
	}

	if !interactive {
		return nil, false, fmt.Errorf("repository contains %d skills; pass --skill <name> or --all in non-interactive mode", len(discovered))
	}
	if selectUI == nil {
		return nil, false, errors.New("interactive multi-select UI unavailable")
	}

	items := make([]tui.MultiSelectItem, 0, len(discovered))
	bySubpath := make(map[string]remote.DiscoveredSkill, len(discovered))
	for _, sk := range discovered {
		source := resolveAddSource(v, lf, spec, overrideSource, sk.Name)
		items = append(items, tui.MultiSelectItem{
			Name:      sk.Name,
			Subpath:   sk.Subpath,
			Installed: v.HasSkill(source, sk.Name),
		})
		bySubpath[sk.Subpath] = sk
	}

	title := cmp.Or(spec.RepoName, spec.RepoURL)
	if spec.Owner != "" && spec.RepoName != "" {
		title = spec.Owner + "/" + spec.RepoName
	}

	res, err := selectUI(tui.MultiSelectOptions{
		Title: title,
		Items: items,
	})
	if err != nil {
		return nil, false, err
	}
	if !res.Confirmed || len(res.Selected) == 0 {
		return nil, true, nil
	}

	for _, item := range res.Selected {
		if sk, ok := bySubpath[item.Subpath]; ok {
			selected = append(selected, sk)
		}
	}
	return selected, false, nil
}

func resolveAddSource(v *vault.Vault, lf *vault.LockFile, spec remote.SourceSpec, overrideSource, skillName string) string {
	if overrideSource != "" {
		return overrideSource
	}
	if spec.Owner == "" {
		return vault.DefaultLocalSource
	}

	base := spec.Owner
	disambiguated := ""
	if spec.RepoName != "" {
		disambiguated = spec.Owner + "--" + spec.RepoName
	}

	if !v.HasSkill(base, skillName) {
		if disambiguated != "" && v.HasSkill(disambiguated, skillName) {
			if entry, ok := lf.Skills[disambiguated+"/"+skillName]; ok && remote.SameRepo(entry.Repo, spec.RepoURL) {
				return disambiguated
			}
		}
		return base
	}

	if entry, ok := lf.Skills[base+"/"+skillName]; ok && remote.SameRepo(entry.Repo, spec.RepoURL) {
		return base
	}
	if disambiguated != "" {
		return disambiguated
	}
	return base
}

func mountAddedSkills(out io.Writer, cfg *config.Config, v *vault.Vault, m *manifest.Manifest, targets, installedRefs []string) error {
	for _, tName := range targets {
		for _, ref := range installedRefs {
			existingAlias := m.Targets[tName].Aliases[ref]
			if err := m.AddSkill(tName, ref, existingAlias); err != nil {
				return fmt.Errorf("adding %s to target %q: %w", ref, tName, err)
			}
		}
	}
	if err := manifest.Save(v.ManifestPath(), m); err != nil {
		return err
	}

	for _, tName := range targets {
		if _, err := reconcileTarget(out, cfg, v, m, tName); err != nil {
			return err
		}
	}
	return nil
}

func normalizeAndValidateTargets(raw []string, cfg *config.Config) ([]string, error) {
	targets := cleanStringList(raw)
	for _, name := range targets {
		if _, ok := cfg.Targets[name]; !ok {
			return nil, fmt.Errorf("unknown target %q (not configured in config.toml)", name)
		}
	}
	return targets, nil
}

func cleanStringList(items []string) []string {
	var out []string
	for _, item := range items {
		s := strings.TrimSpace(item)
		if s == "" || slices.Contains(out, s) {
			continue
		}
		out = append(out, s)
	}
	return out
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
