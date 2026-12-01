package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Env is the configuration that comes from environment variables.
// API keys and other secrets are read where they are used, never stored here.
type Env struct {
	TopicsPath string // DOOT_TOPICS, default topics.yaml
	DBPath     string // DOOT_DB, default doot.db
	Addr       string // DOOT_ADDR, default 127.0.0.1:8080 (loopback only)
	PublicURL  string // DOOT_PUBLIC_URL, the base URL the agent card advertises

	OwnerName   string // DOOT_OWNER_NAME, shown in every answer label; required to serve
	OwnerAddr   string // DOOT_OWNER_ADDR, where the owner's approval page listens (default loopback)
	RatePerHour int    // DOOT_RATE_PER_HOUR, new questions per caller per hour

	OwnerURL      string // DOOT_OWNER_URL, where the owner reaches the page (for links in pings)
	NotifyFormat  string // DOOT_NOTIFY_FORMAT, "text" (default) or "json"
	NotifyDetails bool   // DOOT_NOTIFY_DETAILS, add asker and topic to pings
	NotifyContent bool   // DOOT_NOTIFY_CONTENT, add the (redacted, shortened) question and draft to pings

	// NotifyURL is DOOT_NOTIFY_URL, the webhook that pings the owner. A secret:
	// webhook URLs carry their key. Empty means no pings.
	NotifyURL string

	// OwnerToken is DOOT_OWNER_TOKEN, the password for the owner's page. A secret.
	OwnerToken string

	// HomePage is DOOT_HOME_PAGE: serve the public home page at "/" (default true).
	HomePage bool

	// ModelProvider is DOOT_MODEL_PROVIDER: "anthropic" (default) or "gemini".
	// Model is DOOT_MODEL, an optional model name for that provider.
	ModelProvider string
	Model         string

	// GeminiKey is GEMINI_API_KEY, used only when the provider is "gemini". A secret.
	GeminiKey string

	// AnthropicKey is ANTHROPIC_API_KEY. It is a secret (hard rule 6): it is
	// redacted if Env is ever printed, and never logged.
	AnthropicKey string
}

// String redacts the API key so printing an Env can never leak it.
func (e Env) String() string {
	key := "unset"
	if e.AnthropicKey != "" {
		key = "[redacted]"
	}
	return fmt.Sprintf("Env{TopicsPath:%q DBPath:%q Addr:%q PublicURL:%q OwnerName:%q OwnerAddr:%q HomePage:%t RatePerHour:%d OwnerToken:%s NotifyURL:%s Provider:%s Model:%q GeminiKey:%s AnthropicKey:%s}",
		e.TopicsPath, e.DBPath, e.Addr, e.PublicURL, e.OwnerName, e.OwnerAddr, e.HomePage, e.RatePerHour, redact(e.OwnerToken), redact(e.NotifyURL), e.ModelProvider, e.Model, redact(e.GeminiKey), key)
}

func redact(s string) string {
	if s == "" {
		return "unset"
	}
	return "[redacted]"
}

// MinOwnerTokenLen is the shortest DOOT_OWNER_TOKEN accepted.
const MinOwnerTokenLen = 32

// ModelKey returns the API key for the chosen model provider.
func (e Env) ModelKey() string {
	if e.ModelProvider == "gemini" {
		return e.GeminiKey
	}
	return e.AnthropicKey
}

// GoString makes %#v redact too.
func (e Env) GoString() string { return e.String() }

// RequireServe checks what the running service needs beyond the caller CLI.
func (e Env) RequireServe() error {
	switch e.ModelProvider {
	case "gemini":
		if e.GeminiKey == "" {
			return errors.New("config: GEMINI_API_KEY is not set; DOOT_MODEL_PROVIDER=gemini needs it to answer questions")
		}
	default:
		if e.AnthropicKey == "" {
			return errors.New("config: ANTHROPIC_API_KEY is not set; the agent needs it to answer questions")
		}
	}
	if e.OwnerName == "" {
		return errors.New("config: DOOT_OWNER_NAME is not set; every answer is labeled with the owner's name")
	}
	if len(e.OwnerToken) < MinOwnerTokenLen {
		return fmt.Errorf("config: DOOT_OWNER_TOKEN must be set to a secret of at least %d characters (for example: openssl rand -base64 32)", MinOwnerTokenLen)
	}
	return nil
}

var modelRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)

// DefaultRatePerHour is how many new questions one caller may ask per hour.
const DefaultRatePerHour = 30

// maxRatePerHour guards against a typo turning the limit off in practice.
const maxRatePerHour = 100000

// ValidOwnerName reports whether s is safe to print in an answer label: one
// line, 1 to 64 characters, no control characters.
func ValidOwnerName(s string) bool {
	if s == "" || utf8.RuneCountInString(s) > 64 || s != strings.TrimSpace(s) {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

const (
	defaultTopics = "topics.yaml"
	defaultDB     = "doot.db"

	defaultOwnerAddr = "127.0.0.1:8081"
	defaultAddr      = "127.0.0.1:8080"
	defaultURL       = "http://127.0.0.1:8080"
)

// LoadEnv reads the environment through getenv (os.Getenv in production).
// Changing the listen address without saying how callers reach it is an
// error, so the card can never advertise the wrong place.
func LoadEnv(getenv func(string) string) (Env, error) {
	env := Env{
		TopicsPath: getenv("DOOT_TOPICS"),
		DBPath:     getenv("DOOT_DB"),
		Addr:       getenv("DOOT_ADDR"),
		PublicURL:  getenv("DOOT_PUBLIC_URL"),

		AnthropicKey: getenv("ANTHROPIC_API_KEY"),
		GeminiKey:    getenv("GEMINI_API_KEY"),
		OwnerName:    strings.TrimSpace(getenv("DOOT_OWNER_NAME")),
		OwnerToken:   getenv("DOOT_OWNER_TOKEN"),
		OwnerAddr:    getenv("DOOT_OWNER_ADDR"),
	}
	if env.OwnerName != "" && !ValidOwnerName(env.OwnerName) {
		return Env{}, errors.New("config: DOOT_OWNER_NAME must be 1 to 64 characters on one line, with no control characters")
	}
	switch env.ModelProvider = getenv("DOOT_MODEL_PROVIDER"); env.ModelProvider {
	case "":
		env.ModelProvider = "anthropic"
	case "anthropic", "gemini":
	default:
		return Env{}, errors.New("config: DOOT_MODEL_PROVIDER must be anthropic or gemini")
	}
	if m := getenv("DOOT_MODEL"); m != "" {
		if !modelRE.MatchString(m) {
			return Env{}, errors.New("config: DOOT_MODEL must be a model name: letters, digits, dots, dashes and underscores, up to 100 characters")
		}
		env.Model = m
	}
	if err := env.loadNotify(getenv); err != nil {
		return Env{}, err
	}
	switch getenv("DOOT_HOME_PAGE") {
	case "", "1", "true":
		env.HomePage = true
	case "0", "false":
	default:
		return Env{}, errors.New("config: DOOT_HOME_PAGE must be true or false")
	}
	env.RatePerHour = DefaultRatePerHour
	if v := getenv("DOOT_RATE_PER_HOUR"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxRatePerHour {
			return Env{}, fmt.Errorf("config: DOOT_RATE_PER_HOUR must be a whole number from 1 to %d", maxRatePerHour)
		}
		env.RatePerHour = n
	}
	if env.TopicsPath == "" {
		env.TopicsPath = defaultTopics
	}
	if env.DBPath == "" {
		env.DBPath = defaultDB
	}
	if env.Addr != "" && env.PublicURL == "" {
		return Env{}, errors.New("config: DOOT_PUBLIC_URL is required when DOOT_ADDR is set")
	}
	if env.Addr == "" {
		env.Addr = defaultAddr
	}
	if env.OwnerAddr == "" {
		env.OwnerAddr = defaultOwnerAddr
	}
	if env.OwnerAddr == env.Addr {
		return Env{}, errors.New("config: DOOT_OWNER_ADDR must differ from DOOT_ADDR; the owner page must not share the public listener")
	}
	if env.NotifyURL != "" && env.OwnerURL == "" {
		host, _, err := net.SplitHostPort(env.OwnerAddr)
		if err != nil || !(host == "localhost" || (net.ParseIP(host) != nil && net.ParseIP(host).IsLoopback())) {
			return Env{}, errors.New("config: DOOT_OWNER_URL is required when notifications are on and the owner page is not on loopback")
		}
		env.OwnerURL = "http://" + env.OwnerAddr
	}
	if env.PublicURL == "" {
		env.PublicURL = defaultURL
	}
	return env, nil
}

// loadNotify reads and validates the notification settings. Errors never repeat
// the webhook URL, which is a secret.
func (e *Env) loadNotify(getenv func(string) string) error {
	e.NotifyURL = getenv("DOOT_NOTIFY_URL")
	if e.NotifyURL != "" {
		u, err := url.Parse(e.NotifyURL)
		if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") ||
			(u.Scheme == "http" && !(u.Hostname() == "localhost" || (net.ParseIP(u.Hostname()) != nil && net.ParseIP(u.Hostname()).IsLoopback()))) {
			return errors.New("config: DOOT_NOTIFY_URL must be an https URL (http only for localhost) with a host and no credentials")
		}
	}
	switch e.NotifyFormat = getenv("DOOT_NOTIFY_FORMAT"); e.NotifyFormat {
	case "":
		e.NotifyFormat = "text"
	case "text", "json":
	default:
		return errors.New("config: DOOT_NOTIFY_FORMAT must be text or json")
	}
	switch getenv("DOOT_NOTIFY_DETAILS") {
	case "", "0", "false":
	case "1", "true":
		e.NotifyDetails = true
	default:
		return errors.New("config: DOOT_NOTIFY_DETAILS must be true or false")
	}
	switch getenv("DOOT_NOTIFY_CONTENT") {
	case "", "0", "false":
	case "1", "true":
		if e.NotifyURL == "" {
			return errors.New("config: DOOT_NOTIFY_CONTENT needs DOOT_NOTIFY_URL")
		}
		e.NotifyContent = true
	default:
		return errors.New("config: DOOT_NOTIFY_CONTENT must be true or false")
	}
	if v := getenv("DOOT_OWNER_URL"); v != "" {
		u, err := url.Parse(v)
		if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
			(u.Scheme != "https" && u.Scheme != "http") {
			return errors.New("config: DOOT_OWNER_URL must be an http(s) URL with a host and no credentials, query or fragment")
		}
		e.OwnerURL = strings.TrimRight(u.String(), "/")
	}
	return nil
}
