// Package config loads topics.yaml and environment variables.
// It must fail fast on bad configuration.
package config

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"

	"gopkg.in/yaml.v3"
)

// Answer modes. Anything else is rejected at load time (default deny).
const (
	ModeAuto  = "auto"  // answer at once
	ModeAsk   = "ask"   // owner approves, edits or rejects first
	ModeNever = "never" // always rejected
)

// Topic is one shareable subject the owner exposes to callers.
type Topic struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
	Folder      string `yaml:"folder"`
	Mode        string `yaml:"mode"` // "auto", "ask" or "never"
}

// Config is the loaded configuration.
type Config struct {
	Topics []Topic `yaml:"topics"`
}

var nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// ValidTopicName reports whether s is an acceptable topic name.
func ValidTopicName(s string) bool { return nameRE.MatchString(s) }

// Load reads and validates the topics file at path. On any problem it returns
// a nil Config and an error listing every problem found, so a bad file stops
// startup instead of serving a half-valid policy. Relative folders resolve
// against the directory holding the file, and each must be an existing
// directory.
func Load(path string) (*Config, error) { return load(path, true) }

// Parse is Load without the check that each folder exists. It is for checking
// a deployment's topics file on a machine that does not hold the notes
// (doot config check --no-folders); the service itself always uses Load.
func Parse(path string) (*Config, error) { return load(path, false) }

func load(path string, checkFolders bool) (*Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("config: open %s: %w", path, err)
	}
	defer f.Close()

	var cfg Config
	dec := yaml.NewDecoder(f)
	dec.KnownFields(true) // unknown keys are typos until proven otherwise
	if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("config: parse %s: %w", path, err)
	}

	base, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return nil, fmt.Errorf("config: resolve %s: %w", path, err)
	}
	if err := cfg.validate(base, checkFolders); err != nil {
		return nil, fmt.Errorf("config: %s: %w", path, err)
	}
	return &cfg, nil
}

func (c *Config) validate(base string, checkFolders bool) error {
	if len(c.Topics) == 0 {
		return errors.New("topics: at least one topic is required")
	}
	var errs []error
	seen := map[string]bool{}
	for i := range c.Topics {
		t := &c.Topics[i]
		at := fmt.Sprintf("topics[%d]", i)
		if t.Name != "" {
			at = fmt.Sprintf("topics[%d] (%q)", i, t.Name)
		}

		switch {
		case t.Name == "":
			errs = append(errs, fmt.Errorf("%s: name is required", at))
		case !nameRE.MatchString(t.Name):
			errs = append(errs, fmt.Errorf("%s: name must match %s", at, nameRE))
		case seen[t.Name]:
			errs = append(errs, fmt.Errorf("%s: duplicate topic name", at))
		default:
			seen[t.Name] = true
		}

		switch t.Mode {
		case ModeAuto, ModeAsk, ModeNever:
		case "":
			errs = append(errs, fmt.Errorf("%s: mode is required (auto, ask or never)", at))
		default:
			errs = append(errs, fmt.Errorf("%s: mode %q is not one of auto, ask, never", at, t.Mode))
		}

		if t.Folder == "" {
			errs = append(errs, fmt.Errorf("%s: folder is required", at))
			continue
		}
		folder := t.Folder
		if !filepath.IsAbs(folder) {
			folder = filepath.Join(base, folder)
		}
		folder = filepath.Clean(folder)
		if !checkFolders {
			t.Folder = folder
			continue
		}
		if info, err := os.Stat(folder); err != nil {
			errs = append(errs, fmt.Errorf("%s: folder %q does not exist", at, t.Folder))
		} else if !info.IsDir() {
			errs = append(errs, fmt.Errorf("%s: folder %q is not a directory", at, t.Folder))
		} else {
			t.Folder = folder
		}
	}
	return errors.Join(errs...)
}
