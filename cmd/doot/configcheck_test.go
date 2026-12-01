package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"doot/internal/config"
)

const checkSecret = "OWNER-TOKEN-SECRET-0123456789abcdefghij"

func checkEnv(t *testing.T, vars map[string]string) (config.Env, error) {
	t.Helper()
	dir := t.TempDir()
	topics := filepath.Join(dir, "topics.yaml")
	if err := os.WriteFile(topics, []byte("topics:\n  - name: status\n    folder: /nonexistent/status\n    mode: ask\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	base := map[string]string{
		"DOOT_TOPICS": topics, "DOOT_OWNER_NAME": "Sam", "DOOT_OWNER_TOKEN": checkSecret,
		"ANTHROPIC_API_KEY": "sk-placeholder", "DOOT_ADDR": "[::]:8080", "DOOT_OWNER_ADDR": "[::]:8081",
		"DOOT_PUBLIC_URL": "https://doot.example.com",
	}
	for k, v := range vars {
		if v == "" {
			delete(base, k)
		} else {
			base[k] = v
		}
	}
	return config.LoadEnv(func(k string) string { return base[k] })
}

func runCheck(t *testing.T, env config.Env, envErr error, args ...string) (string, string, error) {
	t.Helper()
	var out, errb bytes.Buffer
	err := configCheck(args, env, envErr, &out, &errb)
	return out.String(), errb.String(), err
}

func TestConfigCheckPasses(t *testing.T) {
	env, envErr := checkEnv(t, map[string]string{
		"DOOT_NOTIFY_URL": "https://ntfy.example.com/topic", "DOOT_OWNER_URL": "http://doot.internal:8081",
	})
	out, _, err := runCheck(t, env, envErr, "--no-folders")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"config ok", "1 topic", "notifications on"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q: %q", want, out)
		}
	}
	if strings.Contains(out, checkSecret) || strings.Contains(out, "ntfy.example.com") {
		t.Fatalf("output holds a secret: %q", out)
	}
}

// Today's outage: notifications on, owner page not on loopback, no owner URL.
func TestConfigCheckCatchesMissingOwnerURL(t *testing.T) {
	env, envErr := checkEnv(t, map[string]string{"DOOT_NOTIFY_URL": "https://ntfy.example.com/topic"})
	_, _, err := runCheck(t, env, envErr, "--no-folders")
	if err == nil || !strings.Contains(err.Error(), "DOOT_OWNER_URL") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "ntfy.example.com") {
		t.Fatal("error repeats the notify URL")
	}
}

func TestConfigCheckCatchesServeRequirements(t *testing.T) {
	env, envErr := checkEnv(t, map[string]string{"DOOT_OWNER_TOKEN": "short"})
	if _, _, err := runCheck(t, env, envErr, "--no-folders"); err == nil || !strings.Contains(err.Error(), "DOOT_OWNER_TOKEN") {
		t.Fatalf("err = %v", err)
	}
	env, envErr = checkEnv(t, map[string]string{"ANTHROPIC_API_KEY": ""})
	if _, _, err := runCheck(t, env, envErr, "--no-folders"); err == nil || !strings.Contains(err.Error(), "ANTHROPIC_API_KEY") {
		t.Fatalf("err = %v", err)
	}
}

func TestConfigCheckTopics(t *testing.T) {
	env, envErr := checkEnv(t, nil)
	// Without --no-folders the missing notes folder is an error, as at startup.
	if _, _, err := runCheck(t, env, envErr); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("err = %v", err)
	}
	bad := filepath.Join(t.TempDir(), "topics.yaml")
	_ = os.WriteFile(bad, []byte("topics:\n  - name: x\n    folder: /a\n    mode: maybe\n"), 0o600)
	env.TopicsPath = bad
	if _, _, err := runCheck(t, env, nil, "--no-folders"); err == nil || !strings.Contains(err.Error(), "mode") {
		t.Fatalf("err = %v", err)
	}
}

func TestConfigCheckReportsEnvErrors(t *testing.T) {
	_, _, err := runCheck(t, config.Env{}, errors.New("config: DOOT_NOTIFY_FORMAT must be text or json"), "--no-folders")
	if err == nil || !strings.Contains(err.Error(), "DOOT_NOTIFY_FORMAT") {
		t.Fatalf("err = %v", err)
	}
}
