package contacts_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"doot/internal/contacts"
)

var (
	sam   = contacts.Colleague{ID: "sam", Name: "Sam Rao", URL: "https://sam.example.com", Caller: "c_123"}
	meera = contacts.Colleague{ID: "meera", Name: "Meera Iyer", URL: "https://meera.example.com", TokenEnv: "DOOT_TOKEN_MEERA"}
)

func TestSaveAndLoadRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "doot")
	if b, err := contacts.Load(dir); err != nil || len(b.Colleagues) != 0 {
		t.Fatalf("a missing file should be an empty book: %+v %v", b, err)
	}
	var b contacts.Book
	for _, c := range []contacts.Colleague{sam, meera} {
		if err := b.Put(c); err != nil {
			t.Fatal(err)
		}
	}
	b.Owner = &contacts.Owner{URL: "http://127.0.0.1:8081", WatchKey: strings.Repeat("ab", 32)}
	if err := contacts.Save(dir, b); err != nil {
		t.Fatal(err)
	}
	got, err := contacts.Load(dir)
	if err != nil || len(got.Colleagues) != 2 || got.Colleagues[0] != sam || *got.Owner != *b.Owner {
		t.Fatalf("got %+v, %v", got, err)
	}
	if runtime.GOOS != "windows" {
		for path, want := range map[string]os.FileMode{dir: 0o700, filepath.Join(dir, "colleagues.json"): 0o600} {
			if fi, _ := os.Stat(path); fi.Mode().Perm() != want {
				t.Errorf("%s has mode %o, want %o", path, fi.Mode().Perm(), want)
			}
		}
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*.*.*")); len(left) != 0 {
		t.Errorf("temporary files left behind: %v", left)
	}
}

func TestPutReplacesAndRemoveForgets(t *testing.T) {
	var b contacts.Book
	_ = b.Put(sam)
	_ = b.Put(meera)
	moved := sam
	moved.URL = "https://new.example.com"
	if err := b.Put(moved); err != nil || len(b.Colleagues) != 2 || b.Colleagues[0].URL != moved.URL {
		t.Fatalf("%+v %v", b, err)
	}
	if !b.Remove("sam") || b.Remove("sam") || len(b.Colleagues) != 1 {
		t.Fatalf("%+v", b)
	}
}

func TestFindByIDOrName(t *testing.T) {
	b := contacts.Book{Colleagues: []contacts.Colleague{sam, meera}}
	for who, want := range map[string]string{"sam": "sam", "Sam": "sam", "meera iyer": "meera", " MEERA IYER ": "meera", "sa": "", "": ""} {
		if c, ok := b.Find(who); c.ID != want || ok != (want != "") {
			t.Errorf("Find(%q) = %q %v", who, c.ID, ok)
		}
	}
}

func TestBadEntriesAreRefusedWithoutRepeatingAToken(t *testing.T) {
	const secret = "tok-SECRET-0123456789"
	bad := map[string]func(*contacts.Colleague){
		"id with a space":     func(c *contacts.Colleague) { c.ID = "sam rao" },
		"id that is a flag":   func(c *contacts.Colleague) { c.ID = "-x" },
		"no name":             func(c *contacts.Colleague) { c.Name = "" },
		"escape in the name":  func(c *contacts.Colleague) { c.Name = "Sam\x1b[2J" },
		"hidden character":    func(c *contacts.Colleague) { c.Name = "Sam\u200bRao" },
		"no address":          func(c *contacts.Colleague) { c.URL = "" },
		"both ways to log in": func(c *contacts.Colleague) { c.TokenEnv = "X" },
		"no way to log in":    func(c *contacts.Colleague) { c.Caller = "" },
		"token, not a name":   func(c *contacts.Colleague) { c.Caller, c.TokenEnv = "", secret },
		"caller id is a flag": func(c *contacts.Colleague) { c.Caller = "--help" },
	}
	for name, change := range bad {
		c := sam
		change(&c)
		var b contacts.Book
		err := b.Put(c)
		if err == nil || len(b.Colleagues) != 0 {
			t.Errorf("%s: accepted", name)
		} else if strings.Contains(err.Error(), secret) {
			t.Errorf("%s: the error repeats the token", name)
		}
	}
	// One person's name must not be another's id, or a question could go to the wrong one.
	b := contacts.Book{Colleagues: []contacts.Colleague{sam}}
	if err := b.Put(contacts.Colleague{ID: "other", Name: "Sam", URL: "https://x.example", Caller: "c1"}); err == nil {
		t.Error("two colleagues answer to sam")
	}
	if err := b.Put(contacts.Colleague{ID: "other", Name: "sam rao", URL: "https://x.example", Caller: "c1"}); err == nil {
		t.Error("two colleagues have the same name")
	}
}

func TestOwnerURL(t *testing.T) {
	for raw, ok := range map[string]bool{
		"http://127.0.0.1:8081": true, "http://localhost:8081/": true, "http://[::1]:8081": true, "https://doot.example.com": true,
		"http://doot.example.com": false, "http://owner:pw@127.0.0.1:8081": false, "file:///etc/passwd": false,
		"http://127.0.0.1:8081/request/1": false, "javascript:alert(1)": false, "": false, "--help": false,
	} {
		if err := contacts.CheckOwnerURL(raw); (err == nil) != ok {
			t.Errorf("CheckOwnerURL(%q) = %v", raw, err)
		}
	}
}

func TestLoadRefusesALooseOrUnknownFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "colleagues.json")
	if err := os.WriteFile(path, []byte(`{"colleagues":[],"token":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := contacts.Load(dir); err == nil {
		t.Error("unknown field accepted")
	}
	if runtime.GOOS == "windows" {
		return
	}
	_ = os.WriteFile(path, []byte(`{"colleagues":[]}`), 0o600)
	_ = os.Chmod(path, 0o644)
	if _, err := contacts.Load(dir); err == nil || !strings.Contains(err.Error(), "chmod 600") {
		t.Errorf("a file others can read was accepted: %v", err)
	}
}

func TestDir(t *testing.T) {
	env := func(v string) func(string) string { return func(string) string { return v } }
	if d, err := contacts.Dir(env("/x/y/")); err != nil || d != "/x/y" {
		t.Errorf("%q %v", d, err)
	}
	if _, err := contacts.Dir(env("relative")); err == nil {
		t.Error("relative DOOT_HOME accepted")
	}
	if d, err := contacts.Dir(env("")); err != nil || filepath.Base(d) != ".doot" {
		t.Errorf("%q %v", d, err)
	}
}
