package config

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

const CurrentVersion = 1

// Config holds machine-local skl settings stored at ~/.config/skl/config.toml.
type Config struct {
	Version   int               `toml:"version"`
	VaultPath string            `toml:"vault_path"`
	Targets   map[string]string `toml:"targets"`
}

// DefaultTargets returns the built-in preset mapping of logical agent names to skill directories.
func DefaultTargets() map[string]string {
	return map[string]string{
		"agents": "~/.agents/skills",
		"agy":    "~/.gemini/config/skills",
		"claude": "~/.claude/skills",
		"codex":  "~/.codex/skills",
		"pi":     "~/.pi/agent/skills",
	}
}

// DefaultPath returns the default config file path (~/.config/skl/config.toml,
// respecting XDG_CONFIG_HOME when set).
func DefaultPath() (string, error) {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "skl", "config.toml"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolving user home directory: %w", err)
	}
	return filepath.Join(home, ".config", "skl", "config.toml"), nil
}

// ExpandPath expands a leading "~" or "~/" to the current user's home directory
// and cleans the resulting path.
func ExpandPath(p string) (string, error) {
	if p == "" {
		return "", nil
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolving user home directory: %w", err)
		}
		if p == "~" {
			return filepath.Clean(home), nil
		}
		return filepath.Clean(filepath.Join(home, p[2:])), nil
	}
	return filepath.Clean(p), nil
}

// Load reads and validates a config.toml file from path.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading config %s: %w", path, err)
	}

	var cfg Config
	if err := toml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parsing config %s: %w", path, err)
	}

	cfg.Version = cmp.Or(cfg.Version, CurrentVersion)
	if cfg.Version < 1 || cfg.Version > CurrentVersion {
		return nil, fmt.Errorf("unsupported config version %d (supported: 1..%d)", cfg.Version, CurrentVersion)
	}
	if strings.TrimSpace(cfg.VaultPath) == "" {
		return nil, errors.New("config missing required vault_path")
	}
	if cfg.Targets == nil {
		cfg.Targets = make(map[string]string)
	}
	if err := validateTargets(cfg.Targets); err != nil {
		return nil, err
	}

	return &cfg, nil
}

// Save writes cfg to path in deterministic TOML format, creating parent directories if needed.
func Save(path string, cfg *Config) error {
	if cfg == nil {
		return errors.New("config is nil")
	}
	if strings.TrimSpace(cfg.VaultPath) == "" {
		return errors.New("config missing required vault_path")
	}

	version := cmp.Or(cfg.Version, CurrentVersion)
	if version < 1 || version > CurrentVersion {
		return fmt.Errorf("unsupported config version %d (supported: 1..%d)", version, CurrentVersion)
	}
	if err := validateTargets(cfg.Targets); err != nil {
		return err
	}

	var buf bytes.Buffer
	fmt.Fprintf(&buf, "version = %d\n", version)
	fmt.Fprintf(&buf, "vault_path = %q\n", cfg.VaultPath)

	if len(cfg.Targets) > 0 {
		buf.WriteString("\n[targets]\n")
		for _, name := range slices.Sorted(maps.Keys(cfg.Targets)) {
			fmt.Fprintf(&buf, "%s = %q\n", formatTOMLKey(name), cfg.Targets[name])
		}
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("creating config directory for %s: %w", path, err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		return fmt.Errorf("writing config %s: %w", path, err)
	}
	return nil
}

// ResolvedVaultPath returns the expanded absolute path of VaultPath.
func (c *Config) ResolvedVaultPath() (string, error) {
	expanded, err := ExpandPath(c.VaultPath)
	if err != nil {
		return "", fmt.Errorf("expanding vault_path: %w", err)
	}
	abs, err := filepath.Abs(expanded)
	if err != nil {
		return "", fmt.Errorf("resolving absolute vault_path: %w", err)
	}
	return abs, nil
}

// ResolvedTargetPath returns the expanded absolute path for a logical target name.
func (c *Config) ResolvedTargetPath(name string) (string, error) {
	raw, ok := c.Targets[name]
	if !ok {
		return "", fmt.Errorf("unknown target %q", name)
	}
	if strings.TrimSpace(raw) == "" {
		return "", fmt.Errorf("target %q has empty path", name)
	}
	expanded, err := ExpandPath(raw)
	if err != nil {
		return "", fmt.Errorf("expanding target %q path: %w", name, err)
	}
	abs, err := filepath.Abs(expanded)
	if err != nil {
		return "", fmt.Errorf("resolving absolute path for target %q: %w", name, err)
	}
	return abs, nil
}

// ResolvedTargets returns all configured targets expanded to absolute paths.
func (c *Config) ResolvedTargets() (map[string]string, error) {
	out := make(map[string]string, len(c.Targets))
	for _, name := range slices.Sorted(maps.Keys(c.Targets)) {
		p, err := c.ResolvedTargetPath(name)
		if err != nil {
			return nil, err
		}
		out[name] = p
	}
	return out, nil
}

// ParentExists reports whether the parent directory of targetPath exists as a directory.
// Used by sync to skip agents not installed on the current machine.
func ParentExists(targetPath string) (bool, error) {
	if strings.TrimSpace(targetPath) == "" {
		return false, errors.New("target path is empty")
	}
	expanded, err := ExpandPath(targetPath)
	if err != nil {
		return false, err
	}
	info, err := os.Stat(filepath.Dir(expanded))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("checking parent directory for %s: %w", targetPath, err)
	}
	return info.IsDir(), nil
}

func validateTargets(targets map[string]string) error {
	for _, name := range slices.Sorted(maps.Keys(targets)) {
		if strings.TrimSpace(name) == "" {
			return errors.New("config contains target with empty name")
		}
		if strings.TrimSpace(targets[name]) == "" {
			return fmt.Errorf("config target %q has empty path", name)
		}
	}
	return nil
}

func formatTOMLKey(k string) string {
	for _, r := range k {
		isBare := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-'
		if !isBare {
			return fmt.Sprintf("%q", k)
		}
	}
	if k == "" {
		return `""`
	}
	return k
}
