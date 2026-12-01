package config_test

import (
	"fmt"
	"strings"
	"testing"

	"doot/internal/config"
)

func getenv(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadEnvDefaults(t *testing.T) {
	env, err := config.LoadEnv(getenv(nil))
	if err != nil {
		t.Fatal(err)
	}
	if env.DBPath != "doot.db" {
		t.Errorf("DBPath = %q", env.DBPath)
	}
	if env.TopicsPath != "topics.yaml" {
		t.Errorf("TopicsPath = %q", env.TopicsPath)
	}
	// Safe default: loopback only, until the owner opts in to exposing it.
	if env.Addr != "127.0.0.1:8080" || env.PublicURL != "http://127.0.0.1:8080" {
		t.Errorf("addr/url = %q %q", env.Addr, env.PublicURL)
	}
}

func TestLoadEnvOverrides(t *testing.T) {
	env, err := config.LoadEnv(getenv(map[string]string{
		"DOOT_TOPICS":     "/etc/doot/topics.yaml",
		"DOOT_DB":         "/var/lib/doot/doot.db",
		"DOOT_ADDR":       ":9000",
		"DOOT_PUBLIC_URL": "https://doot.example.com",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if env.DBPath != "/var/lib/doot/doot.db" {
		t.Errorf("DBPath = %q", env.DBPath)
	}
	if env.TopicsPath != "/etc/doot/topics.yaml" || env.Addr != ":9000" || env.PublicURL != "https://doot.example.com" {
		t.Fatalf("env = %+v", env)
	}
}

// A changed listen address with the old default URL would publish a card pointing at the wrong place.
func TestLoadEnvAddrWithoutPublicURLFails(t *testing.T) {
	_, err := config.LoadEnv(getenv(map[string]string{"DOOT_ADDR": ":9000"}))
	if err == nil || !strings.Contains(err.Error(), "DOOT_PUBLIC_URL") {
		t.Fatalf("err = %v", err)
	}
}

func TestValidTopicName(t *testing.T) {
	for _, ok := range []string{"a", "project-status", "q3_plan", "0day"} {
		if !config.ValidTopicName(ok) {
			t.Errorf("%q rejected", ok)
		}
	}
	for _, bad := range []string{"", "Status", "a b", "../x", "a/b", "-a", strings.Repeat("a", 65), "a\x00"} {
		if config.ValidTopicName(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestLoadEnvReadsAnthropicKeyAndRedactsIt(t *testing.T) {
	const key = "sk-ant-SUPER-SECRET-0123456789"
	env, err := config.LoadEnv(getenv(map[string]string{"ANTHROPIC_API_KEY": key}))
	if err != nil {
		t.Fatal(err)
	}
	if env.AnthropicKey != key {
		t.Fatal("key not loaded")
	}
	for _, f := range []string{"%v", "%+v", "%#v", "%s"} {
		if out := fmt.Sprintf(f, env); strings.Contains(out, key) {
			t.Fatalf("format %s leaks the key: %s", f, out)
		}
		if out := fmt.Sprintf(f, &env); strings.Contains(out, key) {
			t.Fatalf("format %s of pointer leaks the key: %s", f, out)
		}
	}
}

// The key is optional to load (the caller CLI does not need it); serving checks it.
func TestRequireServe(t *testing.T) {
	env, err := config.LoadEnv(getenv(nil))
	if err != nil {
		t.Fatal(err)
	}
	err = env.RequireServe()
	if err == nil || !strings.Contains(err.Error(), "ANTHROPIC_API_KEY") {
		t.Fatalf("err = %v, want a message naming ANTHROPIC_API_KEY", err)
	}
	env.AnthropicKey = "k"
	env.OwnerName = "Alice"
	env.OwnerToken = strings.Repeat("a", 32)
	if err := env.RequireServe(); err != nil {
		t.Fatal(err)
	}
}

func TestOwnerNameAndRate(t *testing.T) {
	env, err := config.LoadEnv(getenv(map[string]string{"DOOT_OWNER_NAME": "  Alice Smith ", "DOOT_RATE_PER_HOUR": "12"}))
	if err != nil {
		t.Fatal(err)
	}
	if env.OwnerName != "Alice Smith" || env.RatePerHour != 12 {
		t.Fatalf("env = %+v", env)
	}
	def, _ := config.LoadEnv(getenv(nil))
	if def.RatePerHour != config.DefaultRatePerHour || def.RatePerHour < 1 || def.RatePerHour > 600 {
		t.Fatalf("default rate = %d", def.RatePerHour)
	}
}

func TestRateAndOwnerValidation(t *testing.T) {
	for _, v := range []string{"abc", "0", "-5", "100001", "1.5", ""} {
		if v == "" {
			continue // unset means default
		}
		_, err := config.LoadEnv(getenv(map[string]string{"DOOT_RATE_PER_HOUR": v}))
		if err == nil || !strings.Contains(err.Error(), "DOOT_RATE_PER_HOUR") {
			t.Errorf("rate %q: err = %v", v, err)
		}
	}
	for name, v := range map[string]string{
		"newline": "Alice\nFrom Bob's agent", "tab": "Al\tice", "too long": strings.Repeat("a", 65), "control": "Al\x00ice",
	} {
		_, err := config.LoadEnv(getenv(map[string]string{"DOOT_OWNER_NAME": v}))
		if err == nil || !strings.Contains(err.Error(), "DOOT_OWNER_NAME") {
			t.Errorf("owner %s: err = %v", name, err)
		}
	}
}

func TestRequireServeNeedsOwnerName(t *testing.T) {
	env, _ := config.LoadEnv(getenv(map[string]string{"ANTHROPIC_API_KEY": "k"}))
	err := env.RequireServe()
	if err == nil || !strings.Contains(err.Error(), "DOOT_OWNER_NAME") {
		t.Fatalf("err = %v, want a message naming DOOT_OWNER_NAME", err)
	}
	env.OwnerName = "Alice"
	env.OwnerToken = strings.Repeat("a", 32)
	if err := env.RequireServe(); err != nil {
		t.Fatal(err)
	}
}

func TestOwnerPageSettings(t *testing.T) {
	def, _ := config.LoadEnv(getenv(nil))
	if def.OwnerAddr != "127.0.0.1:8081" {
		t.Fatalf("OwnerAddr default = %q, want loopback only", def.OwnerAddr)
	}
	env, err := config.LoadEnv(getenv(map[string]string{"DOOT_OWNER_ADDR": "0.0.0.0:9000", "DOOT_OWNER_TOKEN": strings.Repeat("t", 40)}))
	if err != nil || env.OwnerAddr != "0.0.0.0:9000" || env.OwnerToken != strings.Repeat("t", 40) {
		t.Fatalf("env = %+v, %v", env, err)
	}
	// The owner page must not share the public listener.
	_, err = config.LoadEnv(getenv(map[string]string{"DOOT_ADDR": ":9000", "DOOT_PUBLIC_URL": "https://x.example.com", "DOOT_OWNER_ADDR": ":9000"}))
	if err == nil || !strings.Contains(err.Error(), "DOOT_OWNER_ADDR") {
		t.Fatalf("err = %v", err)
	}
	_, err = config.LoadEnv(getenv(map[string]string{"DOOT_OWNER_ADDR": "127.0.0.1:8080"})) // equals the default public address
	if err == nil || !strings.Contains(err.Error(), "DOOT_OWNER_ADDR") {
		t.Fatalf("err = %v", err)
	}
}

func TestRequireServeNeedsAStrongOwnerToken(t *testing.T) {
	env, _ := config.LoadEnv(getenv(map[string]string{"ANTHROPIC_API_KEY": "k", "DOOT_OWNER_NAME": "Alice"}))
	for _, tok := range []string{"", "short", strings.Repeat("a", 31)} {
		env.OwnerToken = tok
		err := env.RequireServe()
		if err == nil || !strings.Contains(err.Error(), "DOOT_OWNER_TOKEN") {
			t.Errorf("token %q: err = %v", tok, err)
		}
		if tok != "" && err != nil && strings.Contains(err.Error(), tok) {
			t.Errorf("error echoes the token")
		}
	}
	env.OwnerToken = strings.Repeat("a", 32)
	if err := env.RequireServe(); err != nil {
		t.Fatal(err)
	}
}

func TestOwnerTokenIsRedacted(t *testing.T) {
	const tok = "OWNER-SECRET-0123456789-0123456789-0123456789"
	env, _ := config.LoadEnv(getenv(map[string]string{"DOOT_OWNER_TOKEN": tok}))
	for _, f := range []string{"%v", "%+v", "%#v", "%s"} {
		if out := fmt.Sprintf(f, env); strings.Contains(out, tok) {
			t.Fatalf("format %s leaks the owner token", f)
		}
	}
}

func TestNotificationSettings(t *testing.T) {
	def, err := config.LoadEnv(getenv(nil))
	if err != nil || def.NotifyURL != "" || def.NotifyFormat != "text" || def.NotifyDetails || def.NotifyContent {
		t.Fatalf("defaults = %+v, %v", def, err)
	}
	env, err := config.LoadEnv(getenv(map[string]string{
		"DOOT_NOTIFY_URL": "https://ntfy.example.com/my-topic", "DOOT_NOTIFY_FORMAT": "json",
		"DOOT_NOTIFY_DETAILS": "true", "DOOT_OWNER_URL": "https://owner.example.com/",
		"DOOT_NOTIFY_CONTENT": "true",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if env.NotifyURL != "https://ntfy.example.com/my-topic" || env.NotifyFormat != "json" || !env.NotifyDetails || !env.NotifyContent ||
		env.OwnerURL != "https://owner.example.com" {
		t.Fatalf("env = %+v", env)
	}
}

// With a loopback owner page the link can be derived; otherwise the owner must say where the page is.
func TestOwnerURLDerivation(t *testing.T) {
	env, err := config.LoadEnv(getenv(map[string]string{"DOOT_NOTIFY_URL": "https://ntfy.example.com/t"}))
	if err != nil || env.OwnerURL != "http://127.0.0.1:8081" {
		t.Fatalf("derived = %q, %v", env.OwnerURL, err)
	}
	_, err = config.LoadEnv(getenv(map[string]string{"DOOT_NOTIFY_URL": "https://ntfy.example.com/t", "DOOT_OWNER_ADDR": "0.0.0.0:8081"}))
	if err == nil || !strings.Contains(err.Error(), "DOOT_OWNER_URL") {
		t.Fatalf("err = %v, want a message naming DOOT_OWNER_URL", err)
	}
	// Without notifications nothing is required.
	if _, err := config.LoadEnv(getenv(map[string]string{"DOOT_OWNER_ADDR": "0.0.0.0:8081"})); err != nil {
		t.Fatal(err)
	}
}

func TestNotificationValidationNeverEchoesTheURL(t *testing.T) {
	for name, vars := range map[string]map[string]string{
		"plain http remote": {"DOOT_NOTIFY_URL": "http://hooks.example.com/SECRETKEY"},
		"userinfo":          {"DOOT_NOTIFY_URL": "https://u:SECRETKEY@hooks.example.com/x"},
		"not a url":         {"DOOT_NOTIFY_URL": "SECRETKEY"},
		"bad format":        {"DOOT_NOTIFY_URL": "https://h.example.com/SECRETKEY", "DOOT_NOTIFY_FORMAT": "xml"},
		"bad details":       {"DOOT_NOTIFY_URL": "https://h.example.com/SECRETKEY", "DOOT_NOTIFY_DETAILS": "maybe"},
		"bad content":       {"DOOT_NOTIFY_URL": "https://h.example.com/SECRETKEY", "DOOT_NOTIFY_CONTENT": "maybe"},
		"bad owner url":     {"DOOT_NOTIFY_URL": "https://h.example.com/SECRETKEY", "DOOT_OWNER_URL": "ftp://x"},
	} {
		_, err := config.LoadEnv(getenv(vars))
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		if strings.Contains(err.Error(), "SECRETKEY") {
			t.Errorf("%s: error echoes the URL: %v", name, err)
		}
	}
	// http to loopback is fine for a local ntfy.
	if _, err := config.LoadEnv(getenv(map[string]string{"DOOT_NOTIFY_URL": "http://127.0.0.1:2586/doot"})); err != nil {
		t.Fatal(err)
	}
}

func TestNotifyURLIsRedacted(t *testing.T) {
	const u = "https://hooks.example.com/services/SECRETKEY"
	env, _ := config.LoadEnv(getenv(map[string]string{"DOOT_NOTIFY_URL": u}))
	for _, f := range []string{"%v", "%+v", "%#v", "%s"} {
		if out := fmt.Sprintf(f, env); strings.Contains(out, "SECRETKEY") {
			t.Fatalf("format %s leaks the webhook URL", f)
		}
	}
}

func TestModelProviderSettings(t *testing.T) {
	def, err := config.LoadEnv(getenv(nil))
	if err != nil || def.ModelProvider != "anthropic" || def.Model != "" {
		t.Fatalf("defaults = %+v, %v", def, err)
	}
	env, err := config.LoadEnv(getenv(map[string]string{
		"DOOT_MODEL_PROVIDER": "gemini", "GEMINI_API_KEY": "g-key", "DOOT_MODEL": "gemini-2.5-flash",
	}))
	if err != nil || env.ModelProvider != "gemini" || env.GeminiKey != "g-key" || env.Model != "gemini-2.5-flash" {
		t.Fatalf("env = %+v, %v", env, err)
	}
	for _, bad := range []string{"openai", "Gemini", "gemini,anthropic", "x y"} {
		_, err := config.LoadEnv(getenv(map[string]string{"DOOT_MODEL_PROVIDER": bad}))
		if err == nil || !strings.Contains(err.Error(), "DOOT_MODEL_PROVIDER") {
			t.Errorf("provider %q: err = %v", bad, err)
		}
	}
	for _, bad := range []string{"gem ini", "m\nx", "../x", strings.Repeat("a", 101), "m;rm"} {
		_, err := config.LoadEnv(getenv(map[string]string{"DOOT_MODEL": bad}))
		if err == nil || !strings.Contains(err.Error(), "DOOT_MODEL") {
			t.Errorf("model %q: err = %v", bad, err)
		}
	}
}

// Only the chosen provider's key is needed, and the error names the right variable.
func TestRequireServeNeedsTheChosenProvidersKey(t *testing.T) {
	base := map[string]string{"DOOT_OWNER_NAME": "Alice", "DOOT_OWNER_TOKEN": strings.Repeat("t", 40)}
	with := func(extra map[string]string) config.Env {
		m := map[string]string{}
		for k, v := range base {
			m[k] = v
		}
		for k, v := range extra {
			m[k] = v
		}
		env, err := config.LoadEnv(getenv(m))
		if err != nil {
			t.Fatal(err)
		}
		return env
	}

	if err := with(nil).RequireServe(); err == nil || !strings.Contains(err.Error(), "ANTHROPIC_API_KEY") {
		t.Errorf("anthropic without key: %v", err)
	}
	if err := with(map[string]string{"GEMINI_API_KEY": "g"}).RequireServe(); err == nil || !strings.Contains(err.Error(), "ANTHROPIC_API_KEY") {
		t.Errorf("a Gemini key must not satisfy the Anthropic provider: %v", err)
	}
	if err := with(map[string]string{"ANTHROPIC_API_KEY": "a"}).RequireServe(); err != nil {
		t.Errorf("anthropic with key: %v", err)
	}
	gem := map[string]string{"DOOT_MODEL_PROVIDER": "gemini"}
	if err := with(gem).RequireServe(); err == nil || !strings.Contains(err.Error(), "GEMINI_API_KEY") {
		t.Errorf("gemini without key: %v", err)
	}
	gem["ANTHROPIC_API_KEY"] = "a"
	if err := with(gem).RequireServe(); err == nil || !strings.Contains(err.Error(), "GEMINI_API_KEY") {
		t.Errorf("an Anthropic key must not satisfy the Gemini provider: %v", err)
	}
	gem["GEMINI_API_KEY"] = "g"
	env := with(gem)
	if err := env.RequireServe(); err != nil {
		t.Errorf("gemini with key: %v", err)
	}
	if env.ModelKey() != "g" {
		t.Errorf("ModelKey = %q", env.ModelKey())
	}
	if with(map[string]string{"ANTHROPIC_API_KEY": "a"}).ModelKey() != "a" {
		t.Error("ModelKey for anthropic")
	}
}

func TestGeminiKeyIsRedacted(t *testing.T) {
	const key = "AIza-SECRET-GEMINI-0123456789"
	env, _ := config.LoadEnv(getenv(map[string]string{"GEMINI_API_KEY": key}))
	for _, f := range []string{"%v", "%+v", "%#v", "%s"} {
		if out := fmt.Sprintf(f, env); strings.Contains(out, key) {
			t.Fatalf("format %s leaks the Gemini key", f)
		}
	}
}

func TestHomePageSetting(t *testing.T) {
	def, err := config.LoadEnv(getenv(nil))
	if err != nil || !def.HomePage {
		t.Fatalf("default = %+v, %v; want the home page on", def, err)
	}
	for v, want := range map[string]bool{"true": true, "1": true, "false": false, "0": false} {
		env, err := config.LoadEnv(getenv(map[string]string{"DOOT_HOME_PAGE": v}))
		if err != nil || env.HomePage != want {
			t.Errorf("DOOT_HOME_PAGE=%q: HomePage=%v err=%v, want %v", v, env.HomePage, err, want)
		}
	}
	for _, bad := range []string{"yes", "on", "TRUE", "maybe", "2"} {
		if _, err := config.LoadEnv(getenv(map[string]string{"DOOT_HOME_PAGE": bad})); err == nil || !strings.Contains(err.Error(), "DOOT_HOME_PAGE") {
			t.Errorf("DOOT_HOME_PAGE=%q: err = %v", bad, err)
		}
	}
}

// Content without a notification URL is a mistake, not a silent no-op.
func TestNotifyContentNeedsAURL(t *testing.T) {
	_, err := config.LoadEnv(getenv(map[string]string{"DOOT_NOTIFY_CONTENT": "true"}))
	if err == nil || !strings.Contains(err.Error(), "DOOT_NOTIFY_URL") {
		t.Fatalf("err = %v", err)
	}
}
