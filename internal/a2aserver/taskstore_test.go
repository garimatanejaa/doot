package a2aserver_test

import (
	"context"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"doot/internal/a2aserver"
)

func TestTaskStoreDefaults(t *testing.T) {
	if a2aserver.DefaultTaskTTL < time.Hour || a2aserver.DefaultTaskTTL > 7*24*time.Hour {
		t.Fatalf("DefaultTaskTTL = %s", a2aserver.DefaultTaskTTL)
	}
	if a2aserver.DefaultMaxTasksPerCaller < 2 || a2aserver.DefaultMaxTasksPerCaller > 10000 {
		t.Fatalf("DefaultMaxTasksPerCaller = %d", a2aserver.DefaultMaxTasksPerCaller)
	}
	for name, m := range map[string]func(*a2aserver.Options){
		"negative ttl": func(o *a2aserver.Options) { o.TaskTTL = -1 },
		"negative cap": func(o *a2aserver.Options) { o.MaxTasksPerCaller = -1 },
	} {
		o := testOptions("https://h.example.com", newFakeCallers())
		m(&o)
		if _, err := a2aserver.New(o); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestTasksExpire(t *testing.T) {
	clock := newClock()
	r := newBounded(t, clock, func(o *a2aserver.Options) { o.TaskTTL = time.Hour; o.RatePerHour = 1000 })
	cl := r.client(t, knownToken)
	task := r.ask(t, cl, "decisions", "q")
	if _, err := follow(cl, task); err != nil {
		t.Fatalf("fresh task: %v", err)
	}

	clock.Advance(61 * time.Minute)
	if _, err := follow(cl, task); err == nil {
		t.Fatal("expired task could still be resumed")
	}
	if got, err := cl.GetTask(context.Background(), &a2a.GetTaskRequest{ID: task.ID}); err == nil {
		t.Fatalf("expired task could still be read: %s", taskJSON(t, got))
	}

	// The parked draft expires with it, so the queue cannot fill with orphans.
	r.ask(t, cl, "decisions", "later question")
	if pend := r.ap.Pending(); len(pend) != 1 || pend[0].Question != "later question" {
		t.Fatalf("pending = %+v", pend)
	}
}

func TestTaskActivityKeepsATaskAlive(t *testing.T) {
	clock := newClock()
	r := newBounded(t, clock, func(o *a2aserver.Options) { o.TaskTTL = time.Hour; o.RatePerHour = 1000 })
	cl := r.client(t, knownToken)
	task := r.ask(t, cl, "decisions", "q")
	for i := 0; i < 3; i++ {
		clock.Advance(40 * time.Minute) // each follow-up refreshes the task
		if _, err := follow(cl, task); err != nil {
			t.Fatalf("follow-up %d: %v", i, err)
		}
	}
}

// At the cap the oldest finished task makes room; open tasks are never evicted.
func TestCapEvictsOldestFinishedTask(t *testing.T) {
	clock := newClock()
	r := newBounded(t, clock, func(o *a2aserver.Options) { o.MaxTasksPerCaller = 2; o.RatePerHour = 1000 })
	cl := r.client(t, knownToken)
	var ids []a2a.TaskID
	for i := 0; i < 4; i++ {
		clock.Advance(time.Minute)
		task := r.ask(t, cl, "status", "q")
		if task.Status.State != a2a.TaskStateCompleted {
			t.Fatalf("answer %d: state = %s", i, task.Status.State)
		}
		ids = append(ids, task.ID)
	}
	if _, err := cl.GetTask(context.Background(), &a2a.GetTaskRequest{ID: ids[0]}); err == nil {
		t.Fatal("the oldest finished task was not evicted")
	}
	if _, err := cl.GetTask(context.Background(), &a2a.GetTaskRequest{ID: ids[3]}); err != nil {
		t.Fatalf("the newest task was lost: %v", err)
	}
}

func TestCapNeverEvictsOpenTasksAndRefusesBeforeCallingTheModel(t *testing.T) {
	clock := newClock()
	r := newBounded(t, clock, func(o *a2aserver.Options) { o.MaxTasksPerCaller = 2; o.RatePerHour = 1000 })
	cl := r.client(t, knownToken)
	first := r.ask(t, cl, "decisions", "one")
	second := r.ask(t, cl, "decisions", "two")
	calls := r.ag.count()

	if task, err := r.tryAsk(cl, "decisions", "three"); err == nil && task.Status.State != a2a.TaskStateFailed && task.Status.State != a2a.TaskStateRejected {
		t.Fatalf("over the cap: state = %s", task.Status.State)
	}
	if task, err := r.tryAsk(cl, "status", "four"); err == nil && task.Status.State == a2a.TaskStateCompleted {
		t.Fatal("an auto answer displaced an open task")
	}
	if r.ag.count() != calls {
		t.Fatalf("the model was called %d more times for requests the store refused", r.ag.count()-calls)
	}
	for _, task := range []*a2a.Task{first, second} {
		if got, err := follow(cl, task); err != nil || got.Status.State != a2a.TaskStateInputRequired {
			t.Fatalf("open task was disturbed: %v %v", got, err)
		}
	}
	if len(r.ap.Pending()) != 2 {
		t.Fatalf("pending = %d, want 2", len(r.ap.Pending()))
	}
}

func TestCapIsPerCaller(t *testing.T) {
	clock := newClock()
	r := newBounded(t, clock, func(o *a2aserver.Options) { o.MaxTasksPerCaller = 1; o.RatePerHour = 1000 })
	a := r.client(t, knownToken)
	b := r.client(t, otherToken)
	r.ask(t, a, "decisions", "a1") // caller A is now at the cap with an open task
	if task := r.ask(t, b, "decisions", "b1"); task.Status.State != a2a.TaskStateInputRequired {
		t.Fatalf("caller B was affected by A's cap: %s", task.Status.State)
	}
}
