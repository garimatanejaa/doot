package a2aserver

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv/taskstore"
)

const (
	// DefaultTaskTTL is how long a task survives without activity.
	DefaultTaskTTL = 24 * time.Hour
	// DefaultMaxTasksPerCaller bounds the tasks one caller can hold.
	DefaultMaxTasksPerCaller = 100
)

// boundedStore is an in-memory taskstore.Store with what the SDK's InMemory
// store lacks: tasks expire after a period of inactivity, and each caller can
// hold only a limited number. At the cap the caller's oldest finished task is
// evicted; open tasks (such as ones waiting for the owner) are never evicted,
// and when only open tasks remain the new one is refused. Tasks belong to the
// caller who created them; anyone else gets "not found". Contents are lost on
// restart.
type boundedStore struct {
	mu    sync.Mutex
	tasks map[a2a.TaskID]*storedTask
	ttl   time.Duration
	max   int
	now   func() time.Time
	auth  taskstore.Authenticator
}

type storedTask struct {
	task    *a2a.Task
	version taskstore.TaskVersion
	user    string
	updated time.Time
}

var _ taskstore.Store = (*boundedStore)(nil)

func newBoundedStore(ttl time.Duration, max int, now func() time.Time, auth taskstore.Authenticator) *boundedStore {
	return &boundedStore{tasks: map[a2a.TaskID]*storedTask{}, ttl: ttl, max: max, now: now, auth: auth}
}

func clone(t *a2a.Task) (*a2a.Task, error) {
	b, err := json.Marshal(t)
	if err != nil {
		return nil, err
	}
	var out a2a.Task
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *boundedStore) user(ctx context.Context) (string, error) {
	u, err := s.auth(ctx)
	if err != nil || u == "" {
		return "", a2a.ErrUnauthenticated
	}
	return u, nil
}

// sweepLocked drops expired tasks.
func (s *boundedStore) sweepLocked(now time.Time) {
	for id, st := range s.tasks {
		if now.Sub(st.updated) > s.ttl {
			delete(s.tasks, id)
		}
	}
}

func (s *boundedStore) Create(ctx context.Context, task *a2a.Task) (taskstore.TaskVersion, error) {
	user, err := s.user(ctx)
	if err != nil {
		return taskstore.TaskVersionMissing, err
	}
	cp, err := clone(task)
	if err != nil {
		return taskstore.TaskVersionMissing, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.sweepLocked(now)
	if _, exists := s.tasks[task.ID]; exists {
		return taskstore.TaskVersionMissing, taskstore.ErrTaskAlreadyExists
	}

	var mine []*storedTask
	for _, st := range s.tasks {
		if st.user == user {
			mine = append(mine, st)
		}
	}
	if len(mine) >= s.max {
		var oldest *storedTask
		for _, st := range mine {
			if st.task.Status.State.Terminal() && (oldest == nil || st.updated.Before(oldest.updated)) {
				oldest = st
			}
		}
		if oldest == nil {
			return taskstore.TaskVersionMissing, fmt.Errorf("%w: too many open tasks", a2a.ErrServerError)
		}
		delete(s.tasks, oldest.task.ID)
	}
	s.tasks[task.ID] = &storedTask{task: cp, version: 1, user: user, updated: now}
	return 1, nil
}

func (s *boundedStore) Update(ctx context.Context, req *taskstore.UpdateRequest) (taskstore.TaskVersion, error) {
	user, err := s.user(ctx)
	if err != nil {
		return taskstore.TaskVersionMissing, err
	}
	cp, err := clone(req.Task)
	if err != nil {
		return taskstore.TaskVersionMissing, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.sweepLocked(now)
	st := s.tasks[req.Task.ID]
	if st == nil || st.user != user {
		return taskstore.TaskVersionMissing, a2a.ErrTaskNotFound
	}
	if req.PrevVersion != taskstore.TaskVersionMissing && st.version != req.PrevVersion {
		return taskstore.TaskVersionMissing, taskstore.ErrConcurrentModification
	}
	st.task, st.version, st.updated = cp, st.version+1, now
	return st.version, nil
}

func (s *boundedStore) Get(ctx context.Context, id a2a.TaskID) (*taskstore.StoredTask, error) {
	user, err := s.user(ctx)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweepLocked(s.now())
	st := s.tasks[id]
	if st == nil || st.user != user {
		return nil, a2a.ErrTaskNotFound
	}
	cp, err := clone(st.task)
	if err != nil {
		return nil, err
	}
	return &taskstore.StoredTask{Task: cp, Version: st.version, User: st.user}, nil
}

// List returns the caller's most recent tasks (one page, no paging token).
func (s *boundedStore) List(ctx context.Context, req *a2a.ListTasksRequest) (*a2a.ListTasksResponse, error) {
	user, err := s.user(ctx)
	if err != nil {
		return nil, err
	}
	size := req.PageSize
	if size == 0 {
		size = 50
	} else if size < 1 || size > 100 {
		return nil, fmt.Errorf("page size must be between 1 and 100: %w", a2a.ErrInvalidRequest)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweepLocked(s.now())
	var mine []*storedTask
	for _, st := range s.tasks {
		if st.user != user ||
			(req.ContextID != "" && st.task.ContextID != req.ContextID) ||
			(req.Status != "" && st.task.Status.State != req.Status) {
			continue
		}
		mine = append(mine, st)
	}
	sort.Slice(mine, func(i, j int) bool { return mine[i].updated.After(mine[j].updated) })
	total := len(mine)
	if len(mine) > size {
		mine = mine[:size]
	}
	out := make([]*a2a.Task, 0, len(mine))
	for _, st := range mine {
		cp, err := clone(st.task)
		if err != nil {
			return nil, err
		}
		out = append(out, cp)
	}
	return &a2a.ListTasksResponse{Tasks: out, TotalSize: total, PageSize: size}, nil
}

// hasRoom reports whether user could create a task now: they are under the cap,
// or one of their finished tasks can be evicted. The interceptor asks this before
// any model call, because the SDK applies Create asynchronously and a refusal
// there would come after the work was done. Create stays the hard bound.
func (s *boundedStore) hasRoom(user string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweepLocked(s.now())
	n := 0
	for _, st := range s.tasks {
		if st.user != user {
			continue
		}
		n++
		if st.task.Status.State.Terminal() {
			return true
		}
	}
	return n < s.max
}
