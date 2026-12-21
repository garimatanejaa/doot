// Package contacts is the asker's address book: which colleagues' Doots can be
// asked, and how to reach the owner's own Doot. It lives in one file in the
// Doot folder (~/.doot by default) and holds no caller token and no private
// key: requests are signed with the key file beside it, or a colleague's token
// is named by an environment variable.
package contacts

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"unicode"
	"unicode/utf8"
)

// HomeEnv moves the Doot folder away from ~/.doot.
const HomeEnv = "DOOT_HOME"

const (
	fileName = "colleagues.json"
	keyName  = "key"
	maxFile  = 256 << 10
	maxBook  = 50
)

// Colleague is one person whose Doot can be asked.
type Colleague struct {
	ID   string `json:"id"`   // short name used by the agent, such as "sam"
	Name string `json:"name"` // shown to people
	URL  string `json:"url"`
	// Caller is the caller id they gave you, for signed requests.
	Caller string `json:"caller,omitempty"`
	// TokenEnv names the environment variable that holds the token they gave
	// you instead. The token itself is never written here.
	TokenEnv string `json:"token_env,omitempty"`
}

// Owner is your own Doot, so the pane can show who is asking you.
type Owner struct {
	URL string `json:"url"` // the owner page, such as http://127.0.0.1:8081
	// WatchKey can only list waiting questions. It cannot open a draft or
	// approve anything (see approval.WatchKey).
	WatchKey string `json:"watch_key"`
}

// Book is the whole file.
type Book struct {
	Colleagues []Colleague `json:"colleagues"`
	Owner      *Owner      `json:"owner,omitempty"`
}

var (
	idRE     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	callerRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
	envRE    = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)
	keyRE    = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// Dir is the Doot folder: DOOT_HOME, or ~/.doot.
func Dir(getenv func(string) string) (string, error) {
	if d := getenv(HomeEnv); d != "" {
		if !filepath.IsAbs(d) {
			return "", errors.New(HomeEnv + " must be an absolute path")
		}
		return filepath.Clean(d), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", errors.New("no home folder found; set " + HomeEnv)
	}
	return filepath.Join(home, ".doot"), nil
}

// KeyFile is where the signing key lives in dir.
func KeyFile(dir string) string { return filepath.Join(dir, keyName) }

// Load reads the book in dir. A missing file is an empty book. Like the key
// file, it is refused when other users can read it.
func Load(dir string) (Book, error) {
	path := filepath.Join(dir, fileName)
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Book{}, nil
	}
	if err != nil {
		return Book{}, fmt.Errorf("could not read %s: %w", path, err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return Book{}, fmt.Errorf("could not read %s: %w", path, err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm()&0o077 != 0 {
		return Book{}, fmt.Errorf("%s is readable by other users; run chmod 600 on it", path)
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil || len(raw) > maxFile {
		return Book{}, fmt.Errorf("could not read %s", path)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var b Book
	if err := dec.Decode(&b); err != nil {
		return Book{}, fmt.Errorf("%s is not valid: %w", path, err)
	}
	if err := b.check(); err != nil {
		return Book{}, fmt.Errorf("%s: %w", path, err)
	}
	return b, nil
}

// Save checks b and replaces the book in dir in one step.
func Save(dir string, b Book) error {
	if err := b.check(); err != nil {
		return err
	}
	if b.Colleagues == nil {
		b.Colleagues = []Colleague{}
	}
	raw, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, fileName+".*") // mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, fileName))
}

// Put adds c, or replaces the colleague with the same id.
func (b *Book) Put(c Colleague) error {
	next := Book{Owner: b.Owner}
	placed := false
	for _, old := range b.Colleagues {
		if old.ID == c.ID {
			old, placed = c, true
		}
		next.Colleagues = append(next.Colleagues, old)
	}
	if !placed {
		next.Colleagues = append(next.Colleagues, c)
	}
	if err := next.check(); err != nil {
		return err
	}
	*b = next
	return nil
}

// Remove drops the colleague with this id and says whether there was one.
func (b *Book) Remove(id string) bool {
	for i, c := range b.Colleagues {
		if c.ID == id {
			b.Colleagues = append(b.Colleagues[:i:i], b.Colleagues[i+1:]...)
			return true
		}
	}
	return false
}

// Find looks a colleague up by id, or by full name in any case.
func (b Book) Find(who string) (Colleague, bool) {
	who = strings.TrimSpace(who)
	for _, c := range b.Colleagues {
		if c.ID == strings.ToLower(who) {
			return c, true
		}
	}
	for _, c := range b.Colleagues {
		if strings.EqualFold(c.Name, who) {
			return c, true
		}
	}
	return Colleague{}, false
}

func (b Book) check() error {
	if len(b.Colleagues) > maxBook {
		return fmt.Errorf("at most %d colleagues", maxBook)
	}
	ids, names := map[string]bool{}, map[string]bool{}
	for _, c := range b.Colleagues {
		if err := c.check(); err != nil {
			return err
		}
		name := strings.ToLower(c.Name)
		// A name that is also someone's id would make Find ambiguous.
		if ids[c.ID] || names[name] || (ids[name] && name != c.ID) || (names[c.ID] && name != c.ID) {
			return fmt.Errorf("two colleagues are both called %q", c.ID)
		}
		ids[c.ID], names[name] = true, true
	}
	if b.Owner != nil {
		if err := CheckOwnerURL(b.Owner.URL); err != nil {
			return err
		}
		if !keyRE.MatchString(b.Owner.WatchKey) {
			return errors.New("the watch key for your own Doot is not valid; run doot cmux --owner again")
		}
	}
	return nil
}

func (c Colleague) check() error {
	switch {
	case !idRE.MatchString(c.ID):
		return errors.New("a colleague's short name uses lowercase letters, digits and -, up to 32 characters")
	case !plainName(c.Name):
		return fmt.Errorf("%s: the name must be 1 to 64 ordinary characters", c.ID)
	case c.URL == "":
		return fmt.Errorf("%s: the address is missing", c.ID)
	case (c.Caller == "") == (c.TokenEnv == ""):
		return fmt.Errorf("%s: give either the caller id they sent you or the name of the variable that holds their token", c.ID)
	case c.Caller != "" && !callerRE.MatchString(c.Caller):
		return fmt.Errorf("%s: that is not a caller id", c.ID)
	case c.TokenEnv != "" && !envRE.MatchString(c.TokenEnv):
		return fmt.Errorf("%s: name an environment variable, not the token itself", c.ID) // never repeat it
	}
	return nil
}

func plainName(s string) bool {
	if s == "" || s != strings.TrimSpace(s) || utf8.RuneCountInString(s) > 64 || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if !unicode.IsPrint(r) || unicode.In(r, unicode.Cf, unicode.Other_Default_Ignorable_Code_Point) {
			return false
		}
	}
	return true
}

// CheckOwnerURL accepts https, or http on this machine, and nothing that could
// carry a password or a path.
func CheckOwnerURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return errors.New("your own Doot's address must look like http://127.0.0.1:8081")
	}
	ip := net.ParseIP(u.Hostname())
	local := u.Hostname() == "localhost" || (ip != nil && ip.IsLoopback())
	if u.Scheme != "https" && !(u.Scheme == "http" && local) {
		return errors.New("your own Doot's address must use https (http is allowed only on this computer)")
	}
	return nil
}
