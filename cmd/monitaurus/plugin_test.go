package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// repoRoot walks up from the test's directory to the directory holding go.mod.
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("could not find go.mod above the test directory")
		}
		dir = parent
	}
}

func pluginDir(t *testing.T) string {
	t.Helper()
	return filepath.Join(repoRoot(t), "contrib", "claude-code")
}

func TestPluginManifestIsValid(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(pluginDir(t), "plugin.json"))
	if err != nil {
		t.Fatalf("read plugin.json: %v", err)
	}
	var manifest struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Version     string `json:"version"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatalf("plugin.json is not valid JSON: %v", err)
	}
	if manifest.Name != "monitaurus" {
		t.Errorf("name = %q, want monitaurus", manifest.Name)
	}
	if manifest.Description == "" {
		t.Error("the manifest must carry a description")
	}
}

// TestPluginHooksWireRealCommands checks the shipped hook configuration
// against the command tree, so a renamed subcommand cannot leave the plugin
// pointing at a command that no longer exists.
func TestPluginHooksWireRealCommands(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(pluginDir(t), "hooks", "hooks.json"))
	if err != nil {
		t.Fatalf("read hooks.json: %v", err)
	}
	var cfg struct {
		Hooks map[string][]struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Type    string `json:"type"`
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("hooks.json is not valid JSON: %v", err)
	}

	want := map[string]struct {
		command string
		matcher string
	}{
		"Stop":       {command: "monitaurus hook stop"},
		"PreToolUse": {command: "monitaurus hook pretooluse", matcher: "Bash"},
	}
	for event, spec := range want {
		matchers, ok := cfg.Hooks[event]
		if !ok || len(matchers) == 0 {
			t.Errorf("hooks.json has no %s entry", event)
			continue
		}
		entry := matchers[0]
		if entry.Matcher != spec.matcher {
			t.Errorf("%s matcher = %q, want %q", event, entry.Matcher, spec.matcher)
		}
		if len(entry.Hooks) == 0 {
			t.Errorf("%s entry runs no hook", event)
			continue
		}
		h := entry.Hooks[0]
		if h.Type != "command" {
			t.Errorf("%s hook type = %q, want command", event, h.Type)
		}
		if h.Command != spec.command {
			t.Errorf("%s command = %q, want %q", event, h.Command, spec.command)
		}
		// The command must resolve in the real tree.
		args := strings.Fields(h.Command)[1:]
		cmd, _, err := newRootCmd().Find(args)
		if err != nil || cmd.Name() != args[len(args)-1] {
			t.Errorf("%s command %q does not resolve to a subcommand: %v", event, h.Command, err)
		}
	}
	if len(cfg.Hooks) != len(want) {
		t.Errorf("hooks.json wires %d events, want exactly %v", len(cfg.Hooks), keysOf(want))
	}
}

func keysOf[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestPluginReadmeDocumentsTheUsagePattern(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(pluginDir(t), "README.md"))
	if err != nil {
		t.Fatalf("read README.md: %v", err)
	}
	doc := string(raw)
	for _, want := range []string{
		"monitaurus hook stop",
		"monitaurus hook pretooluse",
		"monitaurus hook register",
		"monitaurus hook ack",
		"run_in_background",
		"fail open",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("README.md does not mention %q", want)
		}
	}
}
