package task

import (
	"sort"
	"sync"
	"time"
)

// Store is the in-memory, thread-safe registry of tasks. It is the single source
// of truth for task state: the pool updates it as work progresses and the SSE
// hub publishes its snapshots to clients. It survives browser refreshes and is
// cleared only by a server restart (the store is rebuilt on each startup).
type Store struct {
	mu          sync.RWMutex
	tasks       map[string]*Task
	sorted      []*Task
	sortedDirty bool
}

// NewStore returns an empty Store.
func NewStore() *Store {
	return &Store{
		tasks:       make(map[string]*Task),
		sorted:      nil,
		sortedDirty: true,
	}
}

// Add inserts or replaces a task.
func (s *Store) Add(t *Task) {
	s.mu.Lock()
	t.Updated = time.Now().UTC()
	s.tasks[t.ID] = t
	s.sortedDirty = true
	s.mu.Unlock()
}

// Get returns a copy of the task with the given id, or nil when absent.
func (s *Store) Get(id string) *Task {
	s.mu.RLock()
	t, ok := s.tasks[id]
	s.mu.RUnlock()
	if !ok {
		return nil
	}
	return copyTask(t)
}

// SetStatus updates the status (and optional error message) of a task, keeping
// progress at 100% once it is finished.
func (s *Store) SetStatus(id string, status Status, errMsg string) {
	s.mu.Lock()
	t, ok := s.tasks[id]
	if !ok {
		s.mu.Unlock()
		return
	}
	t.Status = status
	t.Error = errMsg
	if status == StatusFinished {
		t.Progress = 100
	} else if status == StatusRunning || status == StatusQueued {
		// Preserve the running byte progress already recorded.
		t.Progress = t.Bytes.Percent()
	}
	t.Updated = time.Now().UTC()
	s.mu.Unlock()
}

// SetBytes updates the byte/file progress and re-derives the percent.
func (s *Store) SetBytes(id string, bp ByteProgress) {
	s.mu.Lock()
	t, ok := s.tasks[id]
	if !ok {
		s.mu.Unlock()
		return
	}
	t.Bytes = bp
	if !t.Status.IsTerminal() {
		t.Progress = bp.Percent()
	}
	t.Updated = time.Now().UTC()
	s.mu.Unlock()
}

// SetMeta replaces a task's operation metadata.
func (s *Store) SetMeta(id string, meta []byte) {
	s.mu.Lock()
	t, ok := s.tasks[id]
	if !ok {
		s.mu.Unlock()
		return
	}
	t.Meta = append([]byte(nil), meta...)
	t.Updated = time.Now().UTC()
	s.mu.Unlock()
}

// List returns every task sorted by creation time, oldest first.
func (s *Store) List() []*Task {
	s.mu.RLock()
	if s.sortedDirty {
		s.mu.RUnlock()
		s.mu.Lock()
		// Double-check after acquiring write lock
		if s.sortedDirty {
			s.rebuildSorted()
		}
		s.mu.Unlock()
		s.mu.RLock()
	}
	out := make([]*Task, len(s.sorted))
	for i, t := range s.sorted {
		out[i] = copyTask(t)
	}
	s.mu.RUnlock()
	return out
}

func (s *Store) rebuildSorted() {
	s.sorted = make([]*Task, 0, len(s.tasks))
	for _, t := range s.tasks {
		s.sorted = append(s.sorted, t)
	}
	sort.Slice(s.sorted, func(i, j int) bool {
		if s.sorted[i].Created.Equal(s.sorted[j].Created) {
			return s.sorted[i].ID < s.sorted[j].ID
		}
		return s.sorted[i].Created.Before(s.sorted[j].Created)
	})
	s.sortedDirty = false
}

// ClearTerminal removes every task in a terminal state (finished, failed or
// cancelled) and returns the removed ids. Running and queued tasks are kept so
// clearing the task panel never destroys active work. This is what makes a
// cleared task stay gone across a browser refresh: the task list snapshot is
// rebuilt from this store.
func (s *Store) ClearTerminal() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	removed := make([]string, 0)
	for id, t := range s.tasks {
		if t.Status.IsTerminal() {
			delete(s.tasks, id)
			removed = append(removed, id)
		}
	}
	sort.Strings(removed)
	s.sortedDirty = true
	return removed
}

// copyTask returns a shallow copy of a task for safe return to callers that must
// not mutate the stored record.
func copyTask(t *Task) *Task {
	cp := *t
	if len(t.Meta) > 0 {
		cp.Meta = append([]byte(nil), t.Meta...)
	}
	return &cp
}
