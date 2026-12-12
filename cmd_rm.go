package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/nickwkt/skl/manifest"
	"github.com/nickwkt/skl/vault"
	"github.com/spf13/cobra"
)

func newRmCmd(opts *appOptions) *cobra.Command {
	var yesFlag bool

	cmd := &cobra.Command{
		Use:   "rm <source>/<skill> [...]",
		Short: "Remove skill(s) from the vault, lock.toml, manifest.toml, and global targets",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			interactive := isTerminal(os.Stdin) && isTerminal(os.Stdout)
			return runRm(cmd.InOrStdin(), cmd.OutOrStdout(), opts, args, yesFlag, interactive)
		},
	}

	cmd.Flags().BoolVarP(&yesFlag, "yes", "y", false, "skip interactive confirmation prompt")
	return cmd
}

type rmTarget struct {
	ref    string
	source string
	name   string
}

func runRm(in io.Reader, out io.Writer, opts *appOptions, rawRefs []string, yes, interactive bool) error {
	if len(rawRefs) == 0 {
		return errors.New("at least one <source>/<skill> reference is required")
	}

	_, _, v, err := openWorkspace(opts)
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

	// Validate every argument up front before mutating any state.
	var targets []rmTarget
	var seen []string
	for _, raw := range rawRefs {
		ref := strings.TrimSpace(raw)
		source, name, err := vault.ParseSkillRef(ref)
		if err != nil {
			return err
		}
		if slices.Contains(seen, ref) {
			continue
		}
		_, inLock := lf.Skills[ref]
		if !v.HasSkill(source, name) && !inLock && !m.HasSkill(ref) {
			return fmt.Errorf("skill %q not found in vault, lock.toml, or manifest.toml", ref)
		}
		seen = append(seen, ref)
		targets = append(targets, rmTarget{ref: ref, source: source, name: name})
	}

	if !yes {
		if !interactive {
			return errors.New("skl rm requires confirmation in an interactive terminal (pass --yes / -y to confirm)")
		}
		fmt.Fprintf(out, "Remove %d skill(s) from vault and unmount from all targets? [y/N]: ", len(targets))
		reader := bufio.NewReader(in)
		line, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return fmt.Errorf("reading confirmation: %w", err)
		}
		ans := strings.ToLower(strings.TrimSpace(line))
		if ans != "y" && ans != "yes" {
			fmt.Fprintln(out, "Cancelled.")
			return nil
		}
	}

	manifestChanged := false
	lockChanged := false
	anyRemoved := false
	var rmErr error

	for _, t := range targets {
		if _, err := v.RemoveSkill(t.source, t.name); err != nil {
			rmErr = err
			break
		}
		anyRemoved = true
		if _, ok := lf.Skills[t.ref]; ok {
			delete(lf.Skills, t.ref)
			lockChanged = true
		}
		if m.RemoveSkill(t.ref) {
			manifestChanged = true
		}
		fmt.Fprintf(out, "rm   %s\n", t.ref)
	}

	var errs []error
	if rmErr != nil {
		errs = append(errs, rmErr)
	}
	if manifestChanged {
		if err := manifest.Save(v.ManifestPath(), m); err != nil {
			errs = append(errs, err)
		}
	}
	if lockChanged {
		if err := vault.SaveLockFile(v.LockPath(), lf); err != nil {
			errs = append(errs, err)
		}
	}
	if anyRemoved || rmErr == nil {
		if err := runSync(out, opts); err != nil {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}
