// Package redact is the output redactor: the last gate every outgoing answer
// passes (hard rule 7). It replaces cloud and API keys, bearer tokens and
// Authorization values, PEM private key blocks, JWTs and Luhn-valid card
// numbers with "[redacted:<rule>]".
//
// It fails closed: input it cannot scrub with confidence (invalid UTF-8, too
// large, a value of an unknown type) returns an error and no output, and the
// caller must not send anything. It is a last layer, not a reason to share
// notes that hold secrets.
package redact

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// MaxInput is the largest text Scrub accepts, in bytes.
const MaxInput = 1 << 20

// ErrScrub is wrapped by every error Scrub and ScrubValue return. Error text
// never holds any of the input.
var ErrScrub = errors.New("redact: cannot scrub")

type rule struct {
	name string
	re   *regexp.Regexp
	// keep, when set, is the index of a leading capture group kept in the output
	// (a header or variable name), so only the value is replaced.
	keep int
	// check, when set, must accept the match for it to be redacted.
	check func(string) bool
}

// rules run in this order. Whole blocks and header values go first so that a
// token inside them is counted once, under the outer rule. Placeholders never
// match any rule, so scrubbing twice changes nothing.
var rules = []rule{
	{name: "private_key", re: regexp.MustCompile(
		`-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----(?:[\s\S]*?-----END [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----|[\s\S]*$)`)},
	{name: "authorization", keep: 1, re: regexp.MustCompile(
		`(?i)(\b(?:proxy-)?authorization["']?\s*[:=]\s*["']?)(?:(?:basic|bearer|token|digest|negotiate|ntlm|apikey|aws4-hmac-sha256)\s+[^\s"',;]+|[A-Za-z0-9\-._~+/=]{16,})`)},
	{name: "bearer_token", re: regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9\-._~+/]{16,}=*`)},
	{name: "jwt", re: regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{2,}\.eyJ[A-Za-z0-9_-]{2,}\.[A-Za-z0-9_-]*`)},
	{name: "aws_key", re: regexp.MustCompile(`\b(?:AKIA|ASIA|ABIA|ACCA|AGPA|AIDA|AIPA|ANPA|ANVA|AROA|APKA|ASCA)[A-Z0-9]{16}\b`)},
	{name: "aws_secret", keep: 1, re: regexp.MustCompile(
		`(?i)(\baws[A-Za-z0-9_\-]{0,20}secret[A-Za-z0-9_\-]{0,20}["']?\s*[:=]\s*["']?)[A-Za-z0-9/+=]{40}\b`)},
	{name: "github_token", re: regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{36,255}|github_pat_[A-Za-z0-9_]{22,255})\b`)},
	{name: "anthropic_key", re: regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_\-]{20,}`)},
	{name: "openai_key", re: regexp.MustCompile(`\bsk-(?:proj-|svcacct-|admin-)?[A-Za-z0-9_\-]{20,}`)},
	{name: "google_key", re: regexp.MustCompile(`\b(?:AIza[0-9A-Za-z_\-]{35}|ya29\.[0-9A-Za-z_\-]{20,})`)},
	{name: "stripe_key", re: regexp.MustCompile(`\b(?:(?:sk|rk)_(?:live|test)_[0-9A-Za-z]{10,}|whsec_[0-9A-Za-z]{20,})`)},
	{name: "slack_token", re: regexp.MustCompile(`\bxox[abposre]-[0-9A-Za-z\-]{10,}`)},
	{name: "slack_webhook", re: regexp.MustCompile(`https://hooks\.slack\.com/(?:services|workflows|triggers)/[A-Za-z0-9/_\-]+`)},
	// Groups of 3 or more digits joined by single spaces or dashes; the whole run
	// must hold 13 to 19 digits and pass Luhn. Longer runs (IDs, all-digit
	// UUIDs) and short groups (lists of single digits) are left alone.
	{name: "card_number", re: regexp.MustCompile(`\b\d{3,19}(?:[ -]\d{3,19})*\b`), check: isCardNumber},
}

// Scrub returns text with every match replaced by "[redacted:<rule>]" and the
// rule name of each replacement, one entry per match (so Count gives counts).
// On error it returns no text and the caller must send nothing.
func Scrub(text string) (clean string, matched []string, err error) {
	defer func() {
		if r := recover(); r != nil {
			clean, matched, err = "", nil, fmt.Errorf("%w: internal error", ErrScrub)
		}
	}()
	if len(text) > MaxInput {
		return "", nil, fmt.Errorf("%w: input larger than %d bytes", ErrScrub, MaxInput)
	}
	if !utf8.ValidString(text) {
		return "", nil, fmt.Errorf("%w: input is not valid UTF-8", ErrScrub)
	}
	for _, r := range rules {
		placeholder := "[redacted:" + r.name + "]"
		text = r.re.ReplaceAllStringFunc(text, func(m string) string {
			if r.check != nil && !r.check(m) {
				return m
			}
			matched = append(matched, r.name)
			if r.keep > 0 {
				if sub := r.re.FindStringSubmatch(m); len(sub) > r.keep {
					return sub[r.keep] + placeholder
				}
			}
			return placeholder
		})
	}
	return text, matched, nil
}

// ScrubValue scrubs every string inside v, which may be a string, a
// map[string]any, a []any or a []string (nested to any depth), and returns a
// scrubbed copy; v is not modified. Booleans, numbers and nil pass through.
// Any other type is an error, so a new kind of metadata cannot slip past.
func ScrubValue(v any) (any, []string, error) {
	var all []string
	out, err := scrubValue(v, &all, 0)
	if err != nil {
		return nil, nil, err
	}
	return out, all, nil
}

const maxDepth = 32

func scrubValue(v any, all *[]string, depth int) (any, error) {
	if depth > maxDepth {
		return nil, fmt.Errorf("%w: value nested too deeply", ErrScrub)
	}
	switch x := v.(type) {
	case nil, bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
		return x, nil
	case string:
		s, m, err := Scrub(x)
		if err != nil {
			return nil, err
		}
		*all = append(*all, m...)
		return s, nil
	case []string:
		out := make([]string, len(x))
		for i, s := range x {
			c, m, err := Scrub(s)
			if err != nil {
				return nil, err
			}
			*all = append(*all, m...)
			out[i] = c
		}
		return out, nil
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			c, err := scrubValue(e, all, depth+1)
			if err != nil {
				return nil, err
			}
			out[i] = c
		}
		return out, nil
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out := make(map[string]any, len(x))
		for _, k := range keys {
			ck, m, err := Scrub(k)
			if err != nil {
				return nil, err
			}
			*all = append(*all, m...)
			c, err := scrubValue(x[k], all, depth+1)
			if err != nil {
				return nil, err
			}
			out[ck] = c
		}
		return out, nil
	default:
		return nil, fmt.Errorf("%w: unsupported value type %T", ErrScrub, v)
	}
}

// Count turns the rule list from Scrub into counts per rule name.
func Count(matched []string) map[string]int {
	if len(matched) == 0 {
		return nil
	}
	out := make(map[string]int, len(matched))
	for _, r := range matched {
		out[r]++
	}
	return out
}

func isCardNumber(m string) bool {
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, m)
	if len(digits) < 13 || len(digits) > 19 {
		return false
	}
	return luhn(digits)
}

func luhn(digits string) bool {
	sum := 0
	double := false
	for i := len(digits) - 1; i >= 0; i-- {
		d := int(digits[i] - '0')
		if double {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		double = !double
	}
	return sum%10 == 0
}
