package outbox_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"doot/internal/outbox"
)

func open(t *testing.T, dir string, now time.Time) *outbox.Box {
	t.Helper()
	b, err := outbox.Open(dir, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	return b
}

var t0 = time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)

func TestTwoProgramsSeeTheSameQuestion(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "asks")
	agent, pane := open(t, dir, t0), open(t, dir, t0.Add(time.Minute))
	q, err := agent.Add(outbox.Question{Colleague: "sam", Name: "Sam Rao", Topic: "decisions", Text: "Why Postgres?", State: outbox.Waiting, TaskID: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pane.Update(q.Ref, func(q *outbox.Question) error { q.State = outbox.Answered; return nil }); err != nil {
		t.Fatal(err)
	}
	got, err := agent.Get(q.Ref)
	if err != nil || got.State != outbox.Answered || got.Text != "Why Postgres?" || !got.UpdatedAt.Equal(t0.Add(time.Minute)) {
		t.Fatalf("%+v %v", got, err)
	}
	if runtime.GOOS != "windows" {
		fi, _ := os.Stat(filepath.Join(dir, q.Ref+".json"))
		di, _ := os.Stat(dir)
		if fi.Mode().Perm() != 0o600 || di.Mode().Perm() != 0o700 {
			t.Errorf("others can read it: file %o folder %o", fi.Mode().Perm(), di.Mode().Perm())
		}
	}
}

// Two panes can be open. Only one of them may act on a click.
func TestOnlyOneProgramWinsAChange(t *testing.T) {
	dir := t.TempDir()
	q, err := open(t, dir, t0).Add(outbox.Question{State: outbox.Held})
	if err != nil {
		t.Fatal(err)
	}
	errTaken := errors.New("taken")
	var wg sync.WaitGroup
	won := make(chan int, 20)
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b, err := outbox.Open(dir, time.Now)
			if err != nil {
				t.Error(err)
				return
			}
			_, err = b.Update(q.Ref, func(q *outbox.Question) error {
				if q.State != outbox.Held {
					return errTaken
				}
				time.Sleep(5 * time.Millisecond) // give the others time to look too
				q.State = outbox.Sending
				return nil
			})
			if err == nil {
				won <- i
			} else if !errors.Is(err, errTaken) {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if len(won) != 1 {
		t.Fatalf("%d programs sent the same question", len(won))
	}
}

func TestARefusedChangeWritesNothing(t *testing.T) {
	b := open(t, t.TempDir(), t0)
	q, _ := b.Add(outbox.Question{State: outbox.Held, Text: "a"})
	no := errors.New("no")
	if _, err := b.Update(q.Ref, func(q *outbox.Question) error { q.Text = "b"; return no }); !errors.Is(err, no) {
		t.Fatal(err)
	}
	if got, _ := b.Get(q.Ref); got.Text != "a" {
		t.Fatalf("written anyway: %+v", got)
	}
}

func TestRefsCannotLeaveTheFolder(t *testing.T) {
	dir := t.TempDir()
	b := open(t, filepath.Join(dir, "asks"), t0)
	_ = os.WriteFile(filepath.Join(dir, "secret.json"), []byte(`{"ref":"../secret"}`), 0o600)
	for _, ref := range []string{"../secret", "", "q-../../../x", "q-ABCDEFGHIJ", "q-aaaaaaaaaa/..", "constructor"} {
		if _, err := b.Get(ref); !errors.Is(err, outbox.ErrNotFound) {
			t.Errorf("Get(%q) = %v", ref, err)
		}
		if _, err := b.Update(ref, func(*outbox.Question) error { return nil }); !errors.Is(err, outbox.ErrNotFound) {
			t.Errorf("Update(%q) = %v", ref, err)
		}
	}
}

func TestOldFinishedQuestionsAreForgottenAndOpenOnesKept(t *testing.T) {
	dir := t.TempDir()
	b := open(t, dir, t0)
	done, _ := b.Add(outbox.Question{State: outbox.Answered})
	waiting, _ := b.Add(outbox.Question{State: outbox.Waiting})
	b = open(t, dir, t0.Add(8*24*time.Hour))
	if _, err := b.Get(done.Ref); !errors.Is(err, outbox.ErrNotFound) {
		t.Errorf("a week-old answer is still on disk: %v", err)
	}
	if _, err := b.Get(waiting.Ref); err != nil {
		t.Errorf("an open question was dropped: %v", err)
	}
}

func TestOpenQuestionsAreLimited(t *testing.T) {
	b := open(t, t.TempDir(), t0)
	for range 50 {
		if _, err := b.Add(outbox.Question{State: outbox.Held}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := b.Add(outbox.Question{State: outbox.Held}); !errors.Is(err, outbox.ErrFull) {
		t.Fatalf("err = %v", err)
	}
}

func TestADamagedFileHidesOnlyItself(t *testing.T) {
	dir := t.TempDir()
	b := open(t, dir, t0)
	q, _ := b.Add(outbox.Question{State: outbox.Waiting})
	_ = os.WriteFile(filepath.Join(dir, "q-aaaaaaaaaa.json"), []byte("{"), 0o600)
	if qs, err := b.List(); err != nil || len(qs) != 1 || qs[0].Ref != q.Ref {
		t.Fatalf("%+v %v", qs, err)
	}
}

func TestALockLeftByACrashIsTakenOver(t *testing.T) {
	dir := t.TempDir()
	b := open(t, dir, t0)
	q, _ := b.Add(outbox.Question{State: outbox.Held})
	lock := filepath.Join(dir, q.Ref+".lock")
	_ = os.WriteFile(lock, nil, 0o600)
	old := time.Now().Add(-time.Minute)
	_ = os.Chtimes(lock, old, old)
	if _, err := b.Update(q.Ref, func(*outbox.Question) error { return nil }); err != nil {
		t.Fatal(err)
	}
}
