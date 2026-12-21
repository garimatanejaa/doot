// Package redact is the output redactor: the last gate every outgoing answer
// passes (hard rule 7). It replaces cloud and API keys, bearer tokens and
// Authorization values, PEM private key blocks, JWTs, passwords in addresses and
// settings, and Luhn-valid card numbers with "[redacted:<rule>]". Notes pass it
// too, before the model reads them.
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
	// check, when set, must accept the match for it to be redacted. With keep
	// set it is given only the value.
	check func(string) bool
	// replace, when set, does the whole replacement itself: it returns the new
	// text and how many secrets it replaced.
	replace func(m, placeholder string) (string, int)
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
	{name: "gitlab_token", re: regexp.MustCompile(`\bgl(?:pat|ptt|dt|rt|cbt|ft)-[A-Za-z0-9_\-]{16,}`)},
	{name: "npm_token", re: regexp.MustCompile(`\bnpm_[A-Za-z0-9]{30,}\b`)},
	{name: "razorpay_key", re: regexp.MustCompile(`\brzp_(?:live|test)_[A-Za-z0-9]{10,}\b`)},
	{name: "sendgrid_key", re: regexp.MustCompile(`\bSG\.[A-Za-z0-9_\-]{16,}\.[A-Za-z0-9_\-]{16,}`)},
	{name: "huggingface_token", re: regexp.MustCompile(`\bhf_[A-Za-z0-9]{30,}\b`)},
	{name: "tailscale_key", re: regexp.MustCompile(`\btskey-[a-z]+-[A-Za-z0-9\-]{12,}`)},
	{name: "fly_token", re: regexp.MustCompile(`\bFlyV1\s+[A-Za-z0-9_,+/=\-]{16,}|\bf(?:m[12]|o1)_[A-Za-z0-9_+/=\-]{20,}`)},
	{name: "slack_webhook", re: regexp.MustCompile(`https://hooks\.slack\.com/(?:services|workflows|triggers)/[A-Za-z0-9/_\-]+`)},
	// postgres://user:password@host, and the same for any other scheme.
	{name: "url_password", keep: 1, re: regexp.MustCompile(`(?i)(\b[a-z][a-z0-9+.\-]{1,20}://[^\s:/@]{0,100}:)[^\s@/\[][^\s@/]{0,200}@`),
		replace: func(m, placeholder string) (string, int) {
			i := strings.Index(m, "://") + 3
			i += strings.Index(m[i:], ":") + 1
			return m[:i] + placeholder + "@", 1
		}},
	// password: ..., API_KEY=... and similar. After the more exact rules, so those
	// keep their names.
	{name: "password", keep: 1, check: looksSecret, re: regexp.MustCompile(
		`(?i)(\b[a-z0-9_.\-]{0,40}(?:password|passwd|passphrase|pwd|secret|credential|api[_\-]?key|access[_\-]?key|private[_\-]?key|token)["']?\s*[:=]\s*["']?)[^\s"',;]{6,200}`)},
	// Groups of 3 or more digits joined by single spaces or dashes. A card number
	// can sit anywhere in the run, next to a security code or an order number.
	{name: "card_number", re: regexp.MustCompile(`\b\d{3,}(?:[ -]\d{3,})*\b`), replace: replaceCards},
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
			if r.replace != nil {
				out, n := r.replace(m, placeholder)
				for range n {
					matched = append(matched, r.name)
				}
				return out
			}
			kept, value := "", m
			if r.keep > 0 {
				if sub := r.re.FindStringSubmatch(m); len(sub) > r.keep {
					kept = sub[r.keep]
					value = m[len(kept):]
				}
			}
			if r.check != nil && !r.check(value) {
				return m
			}
			matched = append(matched, r.name)
			return kept + placeholder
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

// looksSecret tells a value from a sentence: "password: Tr0ub4dor" is one,
// "password: ask Meera" and "token: expired" are not. A real secret almost always
// mixes letters with digits or symbols. Placeholders and addresses are left alone.
func looksSecret(v string) bool {
	v = strings.TrimRight(v, ".!?)")
	if v == "" || strings.ContainsRune("[<$*{(", rune(v[0])) || strings.Contains(v, "://") {
		return false
	}
	letters, others := 0, 0
	for _, r := range v {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
			letters++
		case r == '-' || r == '_' || r == '.' || r == '/': // joins ordinary words too
		default:
			others++
		}
	}
	return len(v) >= 6 && others > 0 && (letters > 0 || others >= 6)
}

// cardShapes are the ways a card number is written in groups.
var cardShapes = [][]int{{4, 4, 4, 4}, {4, 6, 5}, {4, 6, 4}, {4, 4, 4, 4, 3}}

// replaceCards replaces every card number inside a run of digit groups. The whole
// run may be one. Otherwise a single group, or groups in a card's usual shape,
// must also start like a card (2 to 6), so IDs and phone numbers are left alone.
func replaceCards(run, placeholder string) (string, int) {
	type group struct{ start, end int }
	var groups []group
	for i := 0; i < len(run); {
		j := i
		for j < len(run) && run[j] >= '0' && run[j] <= '9' {
			j++
		}
		groups = append(groups, group{i, j})
		i = j + 1
	}
	if isCardNumber(run) {
		return placeholder, 1
	}

	card := make([]bool, len(groups)) // groups that belong to a card number
	isCard := func(from, to int) bool {
		text := run[groups[from].start:groups[to].end]
		return text[0] >= '2' && text[0] <= '6' && isCardNumber(text)
	}
	mark := func(from, to int) {
		for k := from; k <= to; k++ {
			card[k] = true
		}
	}
	for i := range groups {
		if isCard(i, i) {
			mark(i, i)
		}
	shapes:
		for _, shape := range cardShapes {
			if i+len(shape) > len(groups) {
				continue
			}
			for k, n := range shape {
				if groups[i+k].end-groups[i+k].start != n {
					continue shapes
				}
			}
			if isCard(i, i+len(shape)-1) {
				mark(i, i+len(shape)-1)
			}
		}
	}

	var out strings.Builder
	n, last := 0, 0
	for i := 0; i < len(groups); i++ {
		if !card[i] {
			continue
		}
		j := i
		for j+1 < len(groups) && card[j+1] {
			j++
		}
		out.WriteString(run[last:groups[i].start])
		out.WriteString(placeholder)
		n++
		last = groups[j].end
		i = j
	}
	out.WriteString(run[last:])
	return out.String(), n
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
