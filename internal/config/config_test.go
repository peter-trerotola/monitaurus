package config_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/petertrerotola/monitaurus/internal/config"
)

const sample = `
version: 1
defaults:
  timeout: 15m
  mode: all
  interval: 10s
conditions:
  ci-green:
    source: http
    target: https://api.example.com/runs/42
    match:
      jq: .conclusion == "success"
  artifact:
    source: file
    target: ./dist/app.tar.gz
    interval: 2s
`

func TestParse(t *testing.T) {
	f, err := config.Parse([]byte(sample))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if f.Version != 1 {
		t.Errorf("Version = %d, want 1", f.Version)
	}
	if f.Defaults.Timeout != 15*time.Minute {
		t.Errorf("Defaults.Timeout = %s, want 15m", f.Defaults.Timeout)
	}
	if f.Defaults.Mode != "all" {
		t.Errorf("Defaults.Mode = %q, want all", f.Defaults.Mode)
	}
	if f.Defaults.Interval != 10*time.Second {
		t.Errorf("Defaults.Interval = %s, want 10s", f.Defaults.Interval)
	}
	if len(f.Conditions) != 2 {
		t.Fatalf("got %d conditions, want 2", len(f.Conditions))
	}

	ci := f.Conditions["ci-green"]
	if ci.Source != "http" || ci.Target != "https://api.example.com/runs/42" {
		t.Errorf("ci-green = %+v", ci)
	}
	if ci.Match["jq"] != `.conclusion == "success"` {
		t.Errorf("ci-green matchers = %v", ci.Match)
	}
	if art := f.Conditions["artifact"]; art.Interval != 2*time.Second {
		t.Errorf("artifact interval = %s, want 2s", art.Interval)
	}
}

func TestParseEmptyDocument(t *testing.T) {
	f, err := config.Parse(nil)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(f.Conditions) != 0 {
		t.Errorf("an empty document must yield no conditions, got %v", f.Conditions)
	}
}

func TestParseRejectsMalformedYAML(t *testing.T) {
	if _, err := config.Parse([]byte("conditions:\n  - [unclosed")); err == nil {
		t.Error("Parse must report malformed YAML")
	}
}

func TestLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "monitaurus.yaml")
	if err := os.WriteFile(path, []byte(sample), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	f, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(f.Conditions) != 2 {
		t.Errorf("got %d conditions, want 2", len(f.Conditions))
	}
}

func TestLoadMissingFile(t *testing.T) {
	if _, err := config.Load(filepath.Join(t.TempDir(), "absent.yaml")); err == nil {
		t.Error("Load must report a missing file")
	}
}
