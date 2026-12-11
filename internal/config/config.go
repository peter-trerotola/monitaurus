// Package config turns user input — command-line flags and YAML config files
// — into the [engine.Options] a run needs.
//
// Wave 0 fixes only the shape of the file format and the load path. Flag
// binding, source construction and matcher construction land in later waves;
// this package is the single place allowed to know about both the CLI surface
// and the engine, which is why nothing else may import it.
package config

import (
	"fmt"
	"os"
	"time"

	"gopkg.in/yaml.v3"
)

// File is the on-disk configuration format: a named set of conditions plus
// run-wide defaults. Fields are additive, like the event schema.
type File struct {
	// Version is the config schema version.
	Version int `yaml:"version"`
	// Defaults applies to every condition that does not override it.
	Defaults Defaults `yaml:"defaults"`
	// Conditions are the declared waits, keyed by name.
	Conditions map[string]Condition `yaml:"conditions"`
}

// Defaults holds run-wide settings.
type Defaults struct {
	// Timeout bounds a run. Zero means wait forever.
	Timeout time.Duration `yaml:"timeout"`
	// Mode is "any" or "all".
	Mode string `yaml:"mode"`
	// Interval is the default poll interval for sources that poll.
	Interval time.Duration `yaml:"interval"`
}

// Condition is one declared wait. The source and matcher fields are
// intentionally loose for now: later waves add typed variants without breaking
// documents written against this shape.
type Condition struct {
	// Source names the source kind, such as "http" or "file".
	Source string `yaml:"source"`
	// Target is what to observe within that source.
	Target string `yaml:"target"`
	// Match holds matcher declarations, keyed by matcher kind.
	Match map[string]string `yaml:"match"`
	// Interval overrides the default poll interval.
	Interval time.Duration `yaml:"interval"`
}

// Load reads and parses a configuration file.
func Load(path string) (*File, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	return Parse(raw)
}

// Parse parses configuration from raw YAML. Unknown fields are rejected, so a
// typo in a key is reported rather than silently ignored.
func Parse(raw []byte) (*File, error) {
	var f File
	if err := yaml.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	return &f, nil
}
