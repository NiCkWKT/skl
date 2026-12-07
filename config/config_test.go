package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestDefaultTargets(t *testing.T) {
	got := DefaultTargets()
	wantKeys := []string{"agents", "agy", "claude", "codex", "pi"}
	for _, k := range wantKeys {
		if got[k] == "" {
			t.Errorf("DefaultTargets() missing key %q", k)
		}
	}
}

func TestSaveAndLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "skl", "config.toml")

	orig := &Config{
		Version:   CurrentVersion,
		VaultPath: "~/skill-vault",
		Targets:   DefaultTargets(),
	}

	if err := Save(path, orig); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if diff := cmp.Diff(orig, loaded); diff != "" {
		t.Fatalf("round-trip mismatch (-want +got):\n%s", diff)
	}
}

func TestLoadErrors(t *testing.T) {
	tests := []struct {
		name    string
		content string
	}{
		{"missing vault_path", "version = 1\n[targets]\nclaude = \"~/.claude/skills\"\n"},
		{"unsupported version", "version = 99\nvault_path = \"~/vault\"\n"},
		{"negative version", "version = -1\nvault_path = \"~/vault\"\n"},
		{"empty target path", "version = 1\nvault_path = \"~/vault\"\n[targets]\nclaude = \"\"\n"},
		{"whitespace target path", "version = 1\nvault_path = \"~/vault\"\n[targets]\nclaude = \"   \"\n"},
		{"invalid toml", "version = [broken"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "config.toml")
			if err := os.WriteFile(p, []byte(tt.content), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(p); err == nil {
				t.Fatalf("Load() expected error, got nil")
			}
		})
	}
}

func TestExpandPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	tests := []struct {
		in   string
		want string
	}{
		{"~", home},
		{"~/skill-vault", filepath.Join(home, "skill-vault")},
		{"/abs/path", "/abs/path"},
		{"", ""},
	}

	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := ExpandPath(tt.in)
			if err != nil {
				t.Fatalf("ExpandPath(%q) error = %v", tt.in, err)
			}
			if got != tt.want {
				t.Fatalf("ExpandPath(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestParentExists(t *testing.T) {
	dir := t.TempDir()
	existingAgent := filepath.Join(dir, ".claude")
	if err := os.MkdirAll(existingAgent, 0o755); err != nil {
		t.Fatal(err)
	}

	exists, err := ParentExists(filepath.Join(existingAgent, "skills"))
	if err != nil {
		t.Fatalf("ParentExists(existing) error = %v", err)
	}
	if !exists {
		t.Fatalf("ParentExists(existing) = false, want true")
	}

	missing, err := ParentExists(filepath.Join(dir, ".pi", "agent", "skills"))
	if err != nil {
		t.Fatalf("ParentExists(missing) error = %v", err)
	}
	if missing {
		t.Fatalf("ParentExists(missing) = true, want false")
	}

	if _, err := ParentExists(""); err == nil {
		t.Fatalf("ParentExists(\"\") expected error, got nil")
	}
}

func TestResolvedTargetPathRejectsEmpty(t *testing.T) {
	cfg := &Config{
		Version:   CurrentVersion,
		VaultPath: "~/vault",
		Targets:   map[string]string{"claude": "  "},
	}
	if _, err := cfg.ResolvedTargetPath("claude"); err == nil {
		t.Fatalf("ResolvedTargetPath() expected error for empty path, got nil")
	}
}
