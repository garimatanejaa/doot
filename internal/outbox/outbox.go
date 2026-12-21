// Package outbox keeps the questions your agents ask colleagues, one small file
// each, so that an agent session and the Doot pane see the same thing and an
// answer that takes hours is not lost when a session closes. The folder is
// private to you (0700, files 0600).
//
// Everything here is on the asker's own machine. It is a hand-over between your
// own programs, not a defence against another program running as you.
package outbox

import (
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// State is where one question stands.
type State string

const (
	Held     State = "held"     // your agent wants to send it; you have not said yes
	Sending  State = "sending"  // you said yes and it is on its way
	Waiting  State = "waiting"  // their Doot has it; often they are reviewing a draft
	Answered State = "answered" // a labelled answer arrived
	Declined State = "declined" // their Doot will not answer
	Failed   State = "failed"   // no usable reply
	Dropped  State = "dropped"  // you chose not to send it
)

// Done reports whether nothing more will happen to the question.
func (s State) Done() bool {
	return s == Answered || s == Declined || s == Failed || s == Dropped
}

// Question is one question and what came of it.
type Question struct {
	Ref       string `json:"ref"`       // made here, never by a colleague
	Colleague string `json:"colleague"` // id in the address book
	Name      string `json:"name"`
	Topic     string `json:"topic"`
	Text      string `json:"text"` // exactly what is, or would be, sent
	State     State  `json:"state"`

	TaskID string          `json:"task_id,omitempty"`
	Reply  json.RawMessage `json:"reply,omitempty"` // the asker.Result, once there is one
	Note   string          `json:"note,omitempty"`  // why there is no answer, for a person

	// Surface is the cmux terminal the agent runs in, if any.
	Surface string `json:"surface,omitempty"`

	AskedAt   time.Time `json:"asked_at"`
	UpdatedAt time.Time `json:"updated_at"`
	CheckedAt time.Time `json:"checked_at"`

	Told bool `json:"told,omitempty"` // you have been alerted to the current state
	Read bool `json:"read,omitempty"` // the agent has collected the result
}

const (
	maxFile   = 1 << 20
	maxOpen   = 50
	keepDone  = 7 * 24 * time.Hour
	lockStale = 10 * time.Second
	lockWait  = 3 * time.Second
)

var (
	ErrNotFound = errors.New("no question with that ref")
	ErrFull     = errors.New("too many open questions; wait for some answers first")
	refRE       = regexp.MustCompile(`^q-[a-z2-7]{10}$`)
)

// Box is the folder of questions.
type Box struct {
	dir string
	now func() time.Time
}

// Open makes the folder if needed and forgets questions that finished over a
// week ago.
func Open(dir string, now func() time.Time) (*Box, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	b := &Box{dir: dir, now: now}
	qs, err := b.List()
	if err != nil {
		return nil, err
	}
	for _, q := range qs {
		if q.State.Done() && now().Sub(q.UpdatedAt) > keepDone {
			_ = os.Remove(b.path(q.Ref))
		}
	}
	return b, nil
}

func (b *Box) path(ref string) string { return filepath.Join(b.dir, ref+".json") }

// Add stores a new question and gives it its ref.
func (b *Box) Add(q Question) (Question, error) {
	qs, err := b.List()
	if err != nil {
		return Question{}, err
	}
	open := 0
	for _, x := range qs {
		if !x.State.Done() {
			open++
		}
	}
	if open >= maxOpen {
		return Question{}, ErrFull
	}
	var r [7]byte
	if _, err := rand.Read(r[:]); err != nil {
		return Question{}, err
	}
	q.Ref = "q-" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(r[:]))[:10]
	q.AskedAt = b.now().UTC()
	q.UpdatedAt = q.AskedAt
	return q, b.write(q)
}

// Get reads one question.
func (b *Box) Get(ref string) (Question, error) {
	if !refRE.MatchString(ref) {
		return Question{}, ErrNotFound
	}
	f, err := os.Open(b.path(ref))
	if errors.Is(err, fs.ErrNotExist) {
		return Question{}, ErrNotFound
	}
	if err != nil {
		return Question{}, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxFile))
	if err != nil {
		return Question{}, err
	}
	var q Question
	if err := json.Unmarshal(raw, &q); err != nil || q.Ref != ref {
		return Question{}, fmt.Errorf("%s is damaged", b.path(ref))
	}
	return q, nil
}

// List returns every readable question, oldest first.
func (b *Box) List() ([]Question, error) {
	es, err := os.ReadDir(b.dir)
	if err != nil {
		return nil, err
	}
	var out []Question
	for _, e := range es {
		ref, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok {
			continue
		}
		if q, err := b.Get(ref); err == nil {
			out = append(out, q)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].AskedAt.Equal(out[j].AskedAt) {
			return out[i].AskedAt.Before(out[j].AskedAt)
		}
		return out[i].Ref < out[j].Ref
	})
	return out, nil
}

// Update changes one question while no other process can. If f returns an
// error nothing is written and that error comes back.
func (b *Box) Update(ref string, f func(*Question) error) (Question, error) {
	if !refRE.MatchString(ref) {
		return Question{}, ErrNotFound
	}
	unlock, err := b.lock(ref)
	if err != nil {
		return Question{}, err
	}
	defer unlock()
	q, err := b.Get(ref)
	if err != nil {
		return Question{}, err
	}
	before := q.State
	if err := f(&q); err != nil {
		return Question{}, err
	}
	q.Ref = ref
	if q.State != before {
		q.UpdatedAt = b.now().UTC()
	}
	return q, b.write(q)
}

// lock takes a lock file, which works the same on every system. A lock left by
// a program that died is taken over after a few seconds.
func (b *Box) lock(ref string) (func(), error) {
	path := filepath.Join(b.dir, ref+".lock")
	for end := time.Now().Add(lockWait + lockStale); ; {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			f.Close()
			return func() { _ = os.Remove(path) }, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
		if fi, err := os.Stat(path); err == nil && time.Since(fi.ModTime()) > lockStale {
			_ = os.Remove(path)
			continue
		}
		if time.Now().After(end) {
			return nil, errors.New("another Doot program is busy with that question; try again")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (b *Box) write(q Question) error {
	raw, err := json.Marshal(q)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(b.dir, ".tmp-*") // mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), b.path(q.Ref))
}
