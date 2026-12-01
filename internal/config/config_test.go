package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"doot/internal/config"
)

// setup writes yaml as topics.yaml in a temp dir that also holds folders a/ and b/.
func setup(t *testing.T, yaml string) (path, dir string) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"a", "b"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "file.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(dir, "topics.yaml")
	if err := os.WriteFile(path, []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	return path, dir
}

func TestLoadValid(t *testing.T) {
	path, dir := setup(t, `
topics:
  - name: project-status
    description: Current status
    folder: a
    mode: auto
  - name: decisions
    folder: b
    mode: ask
  - name: salaries
    folder: a
    mode: never
`)
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Topics) != 3 {
		t.Fatalf("got %d topics", len(cfg.Topics))
	}
	got := cfg.Topics[0]
	if got.Name != "project-status" || got.Description != "Current status" || got.Mode != config.ModeAuto {
		t.Fatalf("topic 0 = %+v", got)
	}
	// Relative folders resolve against the config file's directory, not the cwd.
	if got.Folder != filepath.Join(dir, "a") {
		t.Fatalf("folder = %q, want %q", got.Folder, filepath.Join(dir, "a"))
	}
	if cfg.Topics[1].Mode != config.ModeAsk || cfg.Topics[2].Mode != config.ModeNever {
		t.Fatalf("modes = %q %q", cfg.Topics[1].Mode, cfg.Topics[2].Mode)
	}
}

func TestLoadAbsoluteFolder(t *testing.T) {
	_, dir := setup(t, "")
	path := filepath.Join(dir, "abs.yaml")
	body := "topics:\n  - name: t\n    folder: " + filepath.Join(dir, "b") + "\n    mode: auto\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Topics[0].Folder != filepath.Join(dir, "b") {
		t.Fatalf("folder = %q", cfg.Topics[0].Folder)
	}
}

func TestLoadFailsFast(t *testing.T) {
	cases := []struct {
		name string
		yaml string
		want string // substring expected in the error
	}{
		{"empty file", ``, "topics"},
		{"no topics", "topics: []\n", "topics"},
		{"malformed yaml", "topics: [\n  - name: x", "yaml"},
		{"unknown top-level field", "topicz: []\n", "topicz"},
		{"unknown topic field", "topics:\n  - name: t\n    folder: a\n    mode: auto\n    modee: ask\n", "modee"},
		{"missing name", "topics:\n  - folder: a\n    mode: auto\n", "name"},
		{"bad name uppercase", "topics:\n  - name: Status\n    folder: a\n    mode: auto\n", "name"},
		{"bad name space", "topics:\n  - name: \"my topic\"\n    folder: a\n    mode: auto\n", "name"},
		{"bad name slash", "topics:\n  - name: \"../x\"\n    folder: a\n    mode: auto\n", "name"},
		{"duplicate name", "topics:\n  - name: t\n    folder: a\n    mode: auto\n  - name: t\n    folder: b\n    mode: ask\n", "duplicate"},
		{"missing folder", "topics:\n  - name: t\n    mode: auto\n", "folder"},
		{"folder does not exist", "topics:\n  - name: t\n    folder: nope\n    mode: auto\n", "folder"},
		{"folder is a file", "topics:\n  - name: t\n    folder: file.md\n    mode: auto\n", "folder"},
		{"missing mode", "topics:\n  - name: t\n    folder: a\n", "mode"},
		{"bad mode", "topics:\n  - name: t\n    folder: a\n    mode: yolo\n", "mode"},
		{"mode wrong case", "topics:\n  - name: t\n    folder: a\n    mode: AUTO\n", "mode"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path, _ := setup(t, tc.yaml)
			cfg, err := config.Load(path)
			if err == nil {
				t.Fatalf("expected error, got %+v", cfg)
			}
			if cfg != nil {
				t.Fatalf("config returned alongside error: %+v", cfg)
			}
			if !strings.Contains(strings.ToLower(err.Error()), tc.want) {
				t.Fatalf("error %q does not mention %q", err, tc.want)
			}
		})
	}
}

func TestLoadMissingFile(t *testing.T) {
	if _, err := config.Load(filepath.Join(t.TempDir(), "topics.yaml")); err == nil {
		t.Fatal("expected error for missing file")
	}
}

// One run reports every problem, so the owner fixes them in one pass.
func TestLoadReportsAllProblems(t *testing.T) {
	path, _ := setup(t, `
topics:
  - name: BAD
    folder: a
    mode: auto
  - name: ok
    folder: nope
    mode: wrong
`)
	_, err := config.Load(path)
	if err == nil {
		t.Fatal("expected error")
	}
	msg := err.Error()
	for _, want := range []string{"BAD", "nope", "wrong"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error %q missing %q", msg, want)
		}
	}
}

// Default deny: the only valid modes are the three documented ones.
func TestModeConstants(t *testing.T) {
	if config.ModeAuto != "auto" || config.ModeAsk != "ask" || config.ModeNever != "never" {
		t.Fatal("mode constants changed")
	}
}

// Parse validates everything Load does except that folders exist, for checking
// a deployment's topics file on a machine that does not hold the notes.
func TestParseSkipsOnlyTheFolderCheck(t *testing.T) {
	path, _ := setup(t, `
topics:
  - name: status
    folder: /data/notes/repo/missing
    mode: auto
`)
	if _, err := config.Load(path); err == nil {
		t.Fatal("Load accepted a missing folder")
	}
	cfg, err := config.Parse(path)
	if err != nil || len(cfg.Topics) != 1 {
		t.Fatalf("Parse = %+v, %v", cfg, err)
	}
	bad, _ := setup(t, `
topics:
  - name: Bad Name
    folder: x
    mode: sometimes
`)
	if _, err := config.Parse(bad); err == nil || !strings.Contains(err.Error(), "mode") {
		t.Fatalf("Parse err = %v, want name and mode problems", err)
	}
}
