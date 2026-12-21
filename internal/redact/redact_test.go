package redact_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"doot/internal/redact"
)

// Test secrets are built by concatenation so no scanner mistakes this file for
// a leak. None of them is a real credential.
var (
	awsKey       = "AKIA" + "IOSFODNN7EXAMPLE"
	awsSecret    = "wJalrXUtnFEMI/K7MDENG/" + "bPxRfiCYEXAMPLEKEY"
	ghToken      = "ghp_" + "abcdefghijklmnopqrstuvwxyz0123456789"
	ghPAT        = "github_pat_" + "11ABCDEFG0123456789_abcdefghijklmnopqrstuvwxyz"
	antKey       = "sk-ant-" + "api03-abcdefghijklmnopqrstuvwxyz012345"
	openaiKey    = "sk-proj-" + "abcdefghijklmnopqrstuvwxyz012345"
	googleKey    = "AIza" + "SyA1234567890abcdefghijklmnopqrstuv"
	stripeKey    = "sk_live_" + "abcdefghijklmnop0123"
	slackToken   = "xoxb-" + "123456789012-abcdefghijkl"
	slackHook    = "https://hooks.slack.com/services/" + "T000/B000/XXXXXXXX"
	bearerTok    = "abc123DEF456ghi789JKL"
	jwt          = "eyJhbGciOiJIUzI1NiJ9" + ".eyJzdWIiOiIxMjM0NTY3ODkwIn0" + ".dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U"
	pemBlock     = "-----BEGIN RSA PRIVATE KEY-----\nMIIEpAIBAAKCAQEA0Z3VS5JJcds3xfn\n/ygWyF8PbnGy0AHB7MhgHcTz6sE2I2yPB\n-----END RSA PRIVATE KEY-----"
	cardSpaced   = "4111 1111 1111 1111"
	cardDashed   = "5500-0000-0000-0004"
	cardPlain    = "378282246310005" // 15-digit Amex test number
	badLuhnCard  = "4111 1111 1111 1112"
	orderNumber  = "Order #2024-0001-5523"
	uuid         = "550e8400-e29b-41d4-a716-446655440000"
	digitUUID    = "12345678-1234-1234-1234-123456789012"
	longID       = "12345678901234567890123"
	phoneNumber  = "+1 415 555 0100"
	isoDate      = "2026-03-01"
	versionLine  = "release 1.2.3 shipped"
	bearerPhrase = "the bearer of bad news"
)

func TestEachRuleIsRedacted(t *testing.T) {
	for _, tc := range []struct {
		name, in, rule string
	}{
		{"aws access key", "key " + awsKey + " here", "aws_key"},
		{"aws secret with context", "aws_secret_access_key = " + awsSecret, "aws_secret"},
		{"github token", "token " + ghToken, "github_token"},
		{"github fine-grained", "pat " + ghPAT, "github_token"},
		{"anthropic key", "ANTHROPIC_API_KEY=" + antKey, "anthropic_key"},
		{"openai key", "key: " + openaiKey, "openai_key"},
		{"google key", "maps " + googleKey, "google_key"},
		{"stripe key", "stripe " + stripeKey, "stripe_key"},
		{"slack token", "slack " + slackToken, "slack_token"},
		{"slack webhook", "post to " + slackHook, "slack_webhook"},
		{"bearer token", "curl -H 'x' Bearer " + bearerTok, "bearer_token"},
		{"authorization header", "Authorization: Basic dXNlcjpwYXNzd29yZA==", "authorization"},
		{"authorization json", `{"authorization": "Token ` + bearerTok + `"}`, "authorization"},
		{"jwt", "session " + jwt + " ok", "jwt"},
		{"pem private key", "key:\n" + pemBlock + "\nafter", "private_key"},
		{"card spaced", "card " + cardSpaced + " exp", "card_number"},
		{"card dashed", "card " + cardDashed, "card_number"},
		{"card plain", "amex " + cardPlain + ".", "card_number"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, rules, err := redact.Scrub(tc.in)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out, "[redacted:"+tc.rule+"]") {
				t.Fatalf("no [redacted:%s] in %q", tc.rule, out)
			}
			if !reflect.DeepEqual(rules, []string{tc.rule}) {
				t.Fatalf("rules = %v, want [%s]", rules, tc.rule)
			}
			for _, secret := range []string{awsKey, awsSecret, ghToken, ghPAT, antKey, openaiKey, googleKey, stripeKey,
				slackToken, slackHook, bearerTok, jwt, "MIIEpAIBAAKCAQEA", "dXNlcjpwYXNzd29yZA", cardSpaced, cardDashed, cardPlain} {
				if strings.Contains(out, secret) {
					t.Fatalf("secret %q survived in %q", secret, out)
				}
			}
		})
	}
}

// A card number is found next to other numbers, whatever they are.
func TestCardNumbersBesideOtherNumbers(t *testing.T) {
	const r = "[redacted:card_number]"
	for in, want := range map[string]string{
		"card 4111 1111 1111 1111 123":                 "card " + r + " 123",
		"card 4111111111111111 123":                    "card " + r + " 123",
		"order 1042 4111 1111 1111 1111":               "order 1042 " + r,
		"4111 1111 1111 1111 5500 0000 0000 0004":      r,
		"amex 3782 822463 10005 1234":                  "amex " + r + " 1234",
		"pay 5500-0000-0000-0004-987 today":            "pay " + r + "-987 today",
		"4111 1111 1111 1111 and 5500 0000 0000 0004.": r + " and " + r + ".",
	} {
		out, _, err := redact.Scrub(in)
		if err != nil || out != want {
			t.Errorf("%q -> %q (%v), want %q", in, out, err, want)
		}
	}
}

func TestPasswordsAndMoreTokens(t *testing.T) {
	for _, tc := range []struct{ in, want, rule string }{
		{"postgres://app:S3cretPw!@db.internal:5432/prod", "postgres://app:[redacted:url_password]@db.internal:5432/prod", "url_password"},
		{"redis://:hunter2@cache:6379", "redis://:[redacted:url_password]@cache:6379", "url_password"},
		{"password: hunter2-very-long", "password: [redacted:password]", "password"},
		{"DB_PASSWORD=Tr0ub4dor&3", "DB_PASSWORD=[redacted:password]", "password"},
		{`{"client_secret": "a8f5f167f44f4964"}`, `{"client_secret": "[redacted:password]"}`, "password"},
		{"glpat-" + "abcdefghij1234567890", "[redacted:gitlab_token]", "gitlab_token"},
		{"npm_" + "abcdefghijklmnopqrstuvwxyz0123456789", "[redacted:npm_token]", "npm_token"},
		{"rzp_live_" + "ABCDEFGHIJKLMN", "[redacted:razorpay_key]", "razorpay_key"},
		{"tskey-" + "auth-kABCDEF1CNTRL-abcdefghijkl", "[redacted:tailscale_key]", "tailscale_key"},
		{"SG." + "abcdefghijklmnopqrst.ABCDEFGHIJKLMNOPQRST", "[redacted:sendgrid_key]", "sendgrid_key"},
	} {
		out, rules, err := redact.Scrub(tc.in)
		if err != nil || out != tc.want {
			t.Errorf("%q -> %q (%v), want %q", tc.in, out, err, tc.want)
		}
		if tc.rule != "" && !reflect.DeepEqual(rules, []string{tc.rule}) {
			t.Errorf("%q: rules = %v, want [%s]", tc.in, rules, tc.rule)
		}
		if again, more, _ := redact.Scrub(out); again != out || len(more) != 0 {
			t.Errorf("second pass changed %q to %q (%v)", out, again, more)
		}
	}
}

// Notes talk about passwords and tokens all the time. Those sentences stay.
func TestTalkingAboutSecretsIsLeftAlone(t *testing.T) {
	for _, in := range []string{
		"Password: ask Meera", "password: rotated on Monday", "The token: expired yesterday.", "secret: https://vault.internal/kv/2",
		"API_KEY=${API_KEY}", "password=<ask the owner>", "token = $DOOT_TOKEN", "Password: available in the vault", "see http://localhost:8080/a@b",
		"api key: see-the-vault", "https://example.com:443/user@host", "PIN 1234 5678 9012 3456", "Aadhaar 2345 6789 0123",
	} {
		if out, rules, err := redact.Scrub(in); err != nil || out != in {
			t.Errorf("%q changed to %q (%v, %v)", in, out, rules, err)
		}
	}
}

func TestPEMBlockIsRemovedWhole(t *testing.T) {
	out, _, err := redact.Scrub("before\n" + pemBlock + "\nafter")
	if err != nil {
		t.Fatal(err)
	}
	if out != "before\n[redacted:private_key]\nafter" {
		t.Fatalf("out = %q", out)
	}
	// An unterminated block is redacted to the end of the text.
	out, _, err = redact.Scrub("x -----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXk\nmore")
	if err != nil {
		t.Fatal(err)
	}
	if out != "x [redacted:private_key]" {
		t.Fatalf("out = %q", out)
	}
}

func TestAuthorizationKeepsHeaderName(t *testing.T) {
	out, _, _ := redact.Scrub("Authorization: Bearer " + bearerTok)
	if out != "Authorization: [redacted:authorization]" {
		t.Fatalf("out = %q", out)
	}
}

func TestLookalikesAreLeftAlone(t *testing.T) {
	for _, in := range []string{
		orderNumber, uuid, digitUUID, longID, badLuhnCard, phoneNumber, isoDate, versionLine, bearerPhrase,
		"Authorization: pending", "the sk-short key", "AKIA is a prefix", "eyJ is base64 for {\"",
		"1 2 3 4 5 6 7 8 9 0 1 2 3 4 5 6", "invoice 4111-1111", "ghp_short",
		"BEGIN PUBLIC KEY is fine", "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----",
	} {
		out, rules, err := redact.Scrub(in)
		if err != nil {
			t.Fatalf("%q: %v", in, err)
		}
		if out != in || len(rules) != 0 {
			t.Fatalf("%q changed to %q (rules %v)", in, out, rules)
		}
	}
}

func TestSeveralMatchesAreCounted(t *testing.T) {
	in := "a " + awsKey + " b " + jwt + " c " + cardSpaced + " d " + awsKey
	out, rules, err := redact.Scrub(in)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"aws_key": 2, "jwt": 1, "card_number": 1}
	if got := redact.Count(rules); !reflect.DeepEqual(got, want) {
		t.Fatalf("counts = %v, want %v (out %q)", got, want, out)
	}
	// Scrubbing again finds nothing: placeholders never match a rule.
	again, rules2, _ := redact.Scrub(out)
	if again != out || len(rules2) != 0 {
		t.Fatalf("second pass changed %q to %q (%v)", out, again, rules2)
	}
}

func TestFailsClosed(t *testing.T) {
	for name, in := range map[string]string{
		"invalid utf-8": "key " + awsKey + "\xff",
		"too large":     strings.Repeat("a", redact.MaxInput+1),
	} {
		t.Run(name, func(t *testing.T) {
			out, rules, err := redact.Scrub(in)
			if err == nil {
				t.Fatal("want an error")
			}
			if !errors.Is(err, redact.ErrScrub) {
				t.Fatalf("err = %v, want ErrScrub", err)
			}
			if out != "" || rules != nil {
				t.Fatalf("on error got out %q rules %v; want nothing", out, rules)
			}
			if strings.Contains(err.Error(), awsKey) {
				t.Fatal("error text holds the input")
			}
		})
	}
}

func TestScrubValueWalksMetadata(t *testing.T) {
	in := map[string]any{
		"label": map[string]any{
			"version":  1,
			"grounded": true,
			"owner":    "Sam " + awsKey,
			"sources":  []any{map[string]any{"path": "keys/" + ghToken + ".md"}},
			"tags":     []string{"ok", jwt},
		},
	}
	out, rules, err := redact.ScrubValue(in)
	if err != nil {
		t.Fatal(err)
	}
	label := out.(map[string]any)["label"].(map[string]any)
	if label["owner"] != "Sam [redacted:aws_key]" || label["version"] != 1 || label["grounded"] != true {
		t.Fatalf("label = %v", label)
	}
	src := label["sources"].([]any)[0].(map[string]any)
	if src["path"] != "keys/[redacted:github_token].md" {
		t.Fatalf("path = %v", src["path"])
	}
	if tags := label["tags"].([]string); tags[0] != "ok" || tags[1] != "[redacted:jwt]" {
		t.Fatalf("tags = %v", tags)
	}
	if got := redact.Count(rules); !reflect.DeepEqual(got, map[string]int{"aws_key": 1, "github_token": 1, "jwt": 1}) {
		t.Fatalf("counts = %v", got)
	}
	// The input is not modified.
	if in["label"].(map[string]any)["owner"] != "Sam "+awsKey {
		t.Fatal("input was changed in place")
	}
}

func TestScrubValueRejectsUnknownTypes(t *testing.T) {
	type secretHolder struct{ Key string }
	for name, v := range map[string]any{
		"struct":     map[string]any{"x": secretHolder{awsKey}},
		"bad string": map[string]any{"x": "\xff"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := redact.ScrubValue(v); !errors.Is(err, redact.ErrScrub) {
				t.Fatalf("err = %v, want ErrScrub", err)
			}
		})
	}
}
