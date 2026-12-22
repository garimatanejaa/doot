package main

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"doot/internal/approval"
	"doot/internal/asker"
	"doot/internal/cmux"
	"doot/internal/contacts"
	"doot/internal/desk"
	"doot/internal/outbox"
	"doot/internal/pane"
	"doot/internal/sigv1"
)

// The asking side for a whole team: an address book of colleagues, one tool
// server for all of them, the Doot pane, and the setup inside cmux.

const (
	ownerTokenEnv   = "DOOT_OWNER_TOKEN"
	defaultOwnerURL = "http://127.0.0.1:8081"
	dialKeep        = 5 * time.Minute
)

func isTeamCommand(args []string) bool {
	return len(args) > 0 && (args[0] == "colleague" || args[0] == "pane" || args[0] == "cmux")
}

func runTeamCommand(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) error {
	switch args[0] {
	case "colleague":
		return colleagueCmd(ctx, args[1:], getenv, stdout, stderr)
	case "pane":
		return paneCmd(ctx, args[1:], getenv, os.Stdin, stdout, stderr)
	}
	return cmuxCmd(ctx, args[1:], getenv, realSystem(), stdout, stderr)
}

// dialer connects to colleagues and keeps the connections for a few minutes.
type dialer struct {
	dir    string
	getenv func(string) string
	mu     sync.Mutex
	kept   map[contacts.Colleague]kept
}

type kept struct {
	client *asker.Client
	until  time.Time
}

func newDialer(dir string, getenv func(string) string) *dialer {
	return &dialer{dir: dir, getenv: getenv, kept: map[contacts.Colleague]kept{}}
}

func (d *dialer) connect(ctx context.Context, c contacts.Colleague) (desk.Client, error) {
	d.mu.Lock()
	k, ok := d.kept[c]
	d.mu.Unlock()
	if ok && time.Now().Before(k.until) {
		return k.client, nil
	}
	o := asker.Options{BaseURL: c.URL}
	if c.Caller != "" {
		key, err := loadPrivateKey(contacts.KeyFile(d.dir))
		if err != nil {
			return nil, err
		}
		o.CallerID, o.PrivateKey = c.Caller, key
	} else if o.Token = d.getenv(c.TokenEnv); o.Token == "" {
		return nil, fmt.Errorf("%s is not set, so %s cannot be asked", c.TokenEnv, c.Name)
	}
	cl, err := asker.New(ctx, o)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	d.kept[c] = kept{cl, time.Now().Add(dialKeep)}
	d.mu.Unlock()
	return cl, nil
}

func (d *dialer) connectID(ctx context.Context, id string) (desk.Client, error) {
	book, err := contacts.Load(d.dir)
	if err != nil {
		return nil, err
	}
	for _, c := range book.Colleagues {
		if c.ID == id {
			return d.connect(ctx, c)
		}
	}
	return nil, errors.New("that colleague is no longer in the address book")
}

// teamDesk is what one agent session asks through.
func teamDesk(getenv func(string) string) (*desk.Desk, error) {
	dir, err := contacts.Dir(getenv)
	if err != nil {
		return nil, err
	}
	box, err := outbox.Open(filepath.Join(dir, "asks"), time.Now)
	if err != nil {
		return nil, err
	}
	return desk.New(desk.Options{
		Box:      box,
		Book:     func() (contacts.Book, error) { return contacts.Load(dir) },
		Connect:  newDialer(dir, getenv).connect,
		Surface:  cmux.Surface(getenv(cmux.SurfaceEnv)),
		PaneOpen: pane.NewLease(dir).Open,
		Now:      time.Now,
	}), nil
}

func serveTeam(ctx context.Context, getenv func(string) string) error {
	d, err := teamDesk(getenv)
	if err != nil {
		return err
	}
	return desk.NewServer(d).Run(ctx, &mcp.StdioTransport{})
}

// ---- doot colleague ----

const colleagueUsage = `usage:
  doot colleague key                         print your public key, to send to a colleague
  doot colleague add ID --url URL --caller CALLER_ID [--name NAME]
  doot colleague add ID --url URL --token-env VARIABLE [--name NAME]
  doot colleague list
  doot colleague remove ID`

func colleagueCmd(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) error {
	dir, err := contacts.Dir(getenv)
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return errors.New(colleagueUsage)
	}
	switch args[0] {
	case "key":
		pub, _, err := ensureKey(dir)
		if err != nil {
			return err
		}
		printKey(stdout, pub)
		return nil
	case "add":
		return colleagueAdd(ctx, dir, args[1:], getenv, stdout, stderr)
	case "list":
		return colleagueList(ctx, dir, getenv, stdout)
	case "remove":
		if len(args) != 2 {
			return errors.New(colleagueUsage)
		}
		book, err := contacts.Load(dir)
		if err != nil {
			return err
		}
		if !book.Remove(args[1]) {
			return errors.New("there is no colleague with that id")
		}
		if err := contacts.Save(dir, book); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "Removed.")
		return nil
	}
	return errors.New(colleagueUsage)
}

func printKey(w io.Writer, pub string) {
	fmt.Fprintf(w, "Your public key: %s\n", pub)
	fmt.Fprintf(w, "It is not a secret. Send it to a colleague who runs Doot. They run:\n  doot caller add --name \"<your name>\" --topics <topics> --public-key %s\nand send you back a caller id and their address.\n", pub)
}

func colleagueAdd(ctx context.Context, dir string, args []string, getenv func(string) string, stdout, stderr io.Writer) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return errors.New(colleagueUsage)
	}
	fs := newFlags("colleague add", stderr)
	c := contacts.Colleague{ID: args[0]}
	fs.StringVar(&c.URL, "url", "", "their Doot's address")
	fs.StringVar(&c.Name, "name", "", "their name")
	fs.StringVar(&c.Caller, "caller", "", "the caller id they gave you")
	fs.StringVar(&c.TokenEnv, "token-env", "", "the variable that holds the token they gave you")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if c.Name == "" {
		c.Name = c.ID
	}
	if err := asker.CheckURL(c.URL); err != nil {
		return err
	}
	book, err := contacts.Load(dir)
	if err != nil {
		return err
	}
	if err := book.Put(c); err != nil {
		return err
	}
	if err := contacts.Save(dir, book); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Added %s.\n", c.Name)
	fmt.Fprintln(stdout, reach(ctx, newDialer(dir, getenv), c))
	return nil
}

func colleagueList(ctx context.Context, dir string, getenv func(string) string, stdout io.Writer) error {
	book, err := contacts.Load(dir)
	if err != nil {
		return err
	}
	if len(book.Colleagues) == 0 {
		fmt.Fprintln(stdout, "No colleagues yet. Add one with: doot colleague add")
		return nil
	}
	d := newDialer(dir, getenv)
	for _, c := range book.Colleagues {
		fmt.Fprintf(stdout, "%s (%s) %s\n  %s\n", c.Name, c.ID, c.URL, reach(ctx, d, c))
	}
	return nil
}

// reach says in one line what a colleague shares, or why they cannot be asked.
func reach(ctx context.Context, d *dialer, c contacts.Colleague) string {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cl, err := d.connect(ctx, c)
	var topics []asker.Topic
	if err == nil {
		topics, err = cl.Topics(ctx)
	}
	if err != nil {
		return "Cannot be asked right now: " + asker.Clean(err.Error(), 300)
	}
	if len(topics) == 0 {
		return "Shares no topics with you yet."
	}
	names := make([]string, len(topics))
	for i, t := range topics {
		names[i] = t.ID
	}
	return "You can ask about: " + strings.Join(names, ", ")
}

// ensureKey returns your public key, making the key pair the first time.
func ensureKey(dir string) (pub string, made bool, err error) {
	path := contacts.KeyFile(dir)
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", false, err
		}
		_, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return "", false, err
		}
		if err := writeKey(path, priv); err != nil {
			return "", false, err
		}
		made = true
	}
	priv, err := loadPrivateKey(path)
	if err != nil {
		return "", false, err
	}
	return sigv1.EncodePublicKey(priv.Public().(ed25519.PublicKey)), made, nil
}

// ---- doot pane ----

func paneCmd(ctx context.Context, args []string, getenv func(string) string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) != 0 {
		return errors.New("usage: doot pane")
	}
	dir, err := contacts.Dir(getenv)
	if err != nil {
		return err
	}
	book, err := contacts.Load(dir)
	if err != nil {
		return err
	}
	box, err := outbox.Open(filepath.Join(dir, "asks"), time.Now)
	if err != nil {
		return err
	}
	lease := pane.NewLease(dir)
	defer lease.Release()
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()

	o := pane.Options{
		Box: box, Connect: newDialer(dir, getenv).connectID,
		Lead: lease.Hold, Now: time.Now, Width: terminalWidth, Color: getenv("NO_COLOR") == "",
	}
	if c := cmux.Find(getenv, exec.LookPath, cmux.Exec); c != nil {
		o.Alerts = c
		defer func() { _ = c.Status(context.Background(), 0) }()
	}
	if book.Owner != nil {
		o.OwnerURL, o.Incoming = book.Owner.URL, pane.Watch(book.Owner.URL, book.Owner.WatchKey)
	}
	return pane.New(o).Run(ctx, stdin, stdout)
}

// terminalWidth asks the terminal through stty, which macOS and Linux have.
func terminalWidth() int {
	cmd := exec.Command("stty", "size")
	cmd.Stdin = os.Stdin
	out, err := cmd.Output()
	var rows, cols int
	if err != nil {
		return 60
	}
	if _, err := fmt.Sscan(string(out), &rows, &cols); err != nil || cols <= 0 {
		return 60
	}
	return cols
}

// ---- doot cmux ----

// system is what setup needs from the computer, so tests can stand in for it.
type system struct {
	self     func() (string, error)
	look     func(string) (string, error)
	run      func(ctx context.Context, name string, args ...string) (string, error)
	cmuxRun  cmux.Run
	password func(prompt string) (string, error)
}

func realSystem() system {
	return system{
		self: os.Executable,
		look: exec.LookPath,
		run: func(ctx context.Context, name string, args ...string) (string, error) {
			ctx, cancel := context.WithTimeout(ctx, time.Minute)
			defer cancel()
			out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
			return string(out), err
		},
		cmuxRun:  cmux.Exec,
		password: readPassword,
	}
}

// cmuxCmd sets everything up and opens the pane. Every step first looks at what
// is there, so running it again is safe.
func cmuxCmd(ctx context.Context, args []string, getenv func(string) string, sys system, stdout, stderr io.Writer) error {
	fs := newFlags("cmux", stderr)
	owner := fs.String("owner", "", "your own Doot's approval page, such as "+defaultOwnerURL+", to see who is asking you")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	self, err := sys.self()
	if err != nil {
		return err
	}
	if strings.Contains(self, "go-build") {
		return errors.New("this copy of Doot disappears when it stops; install one first: brew install garimatanejaa/tap/doot")
	}
	self = lasting(self, sys.look)
	dir, err := contacts.Dir(getenv)
	if err != nil {
		return err
	}

	pub, made, err := ensureKey(dir)
	if err != nil {
		return err
	}
	if made {
		fmt.Fprintln(stdout, "Made your key.")
	}
	book, err := contacts.Load(dir)
	if err != nil {
		return err
	}

	if err := joinClaude(ctx, sys, self, stdout); err != nil {
		return err
	}

	if *owner != "" || (book.Owner == nil && getenv(ownerTokenEnv) != "") {
		if *owner == "" {
			*owner = defaultOwnerURL
		}
		if err := joinOwner(ctx, dir, &book, *owner, getenv, sys); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "Connected your own Doot. Questions for you will show in the pane.")
	} else if book.Owner == nil {
		fmt.Fprintln(stdout, "To see who is asking you, run this again with --owner "+defaultOwnerURL)
	}

	if len(book.Colleagues) == 0 {
		fmt.Fprintln(stdout)
		printKey(stdout, pub)
		fmt.Fprintln(stdout, "Then add them:\n  doot colleague add <id> --url <address> --caller <caller id>")
	}

	fmt.Fprintln(stdout)
	c := cmux.Find(getenv, sys.look, sys.cmuxRun)
	switch {
	case c == nil:
		fmt.Fprintln(stdout, "This terminal is not cmux. Run doot cmux again inside cmux, or run doot pane in any terminal.")
	case pane.NewLease(dir).Open():
		fmt.Fprintln(stdout, "The Doot pane is already open.")
	default:
		argv := []string{self, "pane"}
		if home := getenv(contacts.HomeEnv); home != "" {
			argv = append([]string{"env", contacts.HomeEnv + "=" + home}, argv...) // the Dock starts a fresh shell
		}
		if err := c.OpenDock(ctx, argv...); err != nil {
			fmt.Fprintln(stdout, "cmux could not open the pane (this needs cmux 0.65 or newer). Run doot pane in a split instead.")
			return nil
		}
		fmt.Fprintln(stdout, "Opened the Doot pane in the Dock, on the right.")
	}
	return nil
}

// lasting prefers the doot on your PATH when it is this same program. Homebrew
// keeps each version in its own folder and deletes the old one on an update, so
// nothing that outlives this run may point into that folder.
func lasting(self string, look func(string) (string, error)) string {
	onPath, err := look("doot")
	if err != nil || !filepath.IsAbs(onPath) {
		return self
	}
	a, errA := filepath.EvalSymlinks(onPath)
	b, errB := filepath.EvalSymlinks(self)
	if errA != nil || errB != nil || a != b {
		return self
	}
	return onPath
}

// joinClaude gives Claude Code the Doot tools, for every project.
func joinClaude(ctx context.Context, sys system, self string, stdout io.Writer) error {
	claude, err := sys.look("claude")
	if err != nil {
		fmt.Fprintf(stdout, "Claude Code was not found. For another agent, add this tool server: %s ask-mcp\n", self)
		return nil
	}
	if out, err := sys.run(ctx, claude, "mcp", "get", "doot"); err == nil {
		if hasField(out, "Command", self) && hasField(out, "Args", "ask-mcp") {
			fmt.Fprintln(stdout, "Claude Code already has the Doot tools.")
			return nil
		}
		fmt.Fprintln(stdout, "Claude Code has a different tool server called doot, so it was left alone. To replace it, run: claude mcp remove doot\nThen run doot cmux again.")
		return nil
	}
	if out, err := sys.run(ctx, claude, "mcp", "add", "--scope", "user", "doot", "--", self, "ask-mcp"); err != nil {
		return fmt.Errorf("claude code did not take the doot tools: %s", asker.Clean(strings.TrimSpace(out), 300))
	}
	fmt.Fprintln(stdout, "Added the Doot tools to Claude Code. Sessions that are open now need a restart.")
	return nil
}

func hasField(out, name, value string) bool {
	for _, l := range strings.Split(out, "\n") {
		if strings.TrimSpace(l) == name+": "+value {
			return true
		}
	}
	return false
}

// joinOwner connects your own Doot. Your password is used once to make a key
// that can only list questions. Only that key is saved.
func joinOwner(ctx context.Context, dir string, book *contacts.Book, url string, getenv func(string) string, sys system) error {
	if err := contacts.CheckOwnerURL(url); err != nil {
		return err
	}
	password := getenv(ownerTokenEnv)
	if password == "" {
		var err error
		if password, err = sys.password("Your Doot password (" + ownerTokenEnv + "): "); err != nil {
			return err
		}
	}
	o := contacts.Owner{URL: url, WatchKey: approval.WatchKey(password)}
	if _, err := pane.Watch(o.URL, o.WatchKey)(ctx); err != nil {
		return fmt.Errorf("could not connect your own Doot at %s: %w", url, err)
	}
	book.Owner = &o
	return contacts.Save(dir, *book)
}

// readPassword reads a line without showing it.
func readPassword(prompt string) (string, error) {
	fmt.Fprint(os.Stderr, prompt)
	hide := func(arg string) error {
		cmd := exec.Command("stty", arg)
		cmd.Stdin = os.Stdin
		return cmd.Run()
	}
	if hide("-echo") == nil {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt)
		done := make(chan struct{})
		defer func() {
			close(done)
			signal.Stop(sig)
			_ = hide("echo")
			fmt.Fprintln(os.Stderr)
		}()
		go func() {
			select {
			case <-sig: // leave the terminal as it was
				_ = hide("echo")
				os.Exit(130)
			case <-done:
			}
		}()
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if line = strings.TrimSpace(line); line == "" {
		if err == nil {
			err = errors.New("no password was typed")
		}
		return "", err
	}
	return line, nil
}
