package task

import (
	"reflect"
	"testing"
	"time"
)

// TestStoreClearTerminal verifies that clearing the task panel removes only
// terminal records: finished, failed and cancelled tasks disappear (so they do
// not return in the snapshot after a page refresh) while running and queued work
// stays tracked.
func TestStoreClearTerminal(t *testing.T) {
	s := NewStore()
	s.Add(&Task{ID: "run", Type: "copy", Status: StatusRunning})
	s.Add(&Task{ID: "queued", Type: "copy", Status: StatusQueued})
	s.Add(&Task{ID: "finished", Type: "upload", Status: StatusFinished})
	s.Add(&Task{ID: "failed", Type: "upload", Status: StatusFailed})
	s.Add(&Task{ID: "cancelled", Type: "copy", Status: StatusCancelled})

	removed := s.ClearTerminal()
	want := []string{"cancelled", "failed", "finished"}
	if !reflect.DeepEqual(removed, want) {
		t.Fatalf("ClearTerminal() = %v, want %v", removed, want)
	}

	remaining := s.List()
	ids := make([]string, 0, len(remaining))
	for _, task := range remaining {
		ids = append(ids, task.ID)
	}
	if !reflect.DeepEqual(ids, []string{"queued", "run"}) {
		t.Fatalf("remaining tasks = %v, want [queued run]", ids)
	}

	// A second clear finds no terminal tasks and leaves the active ones alone.
	if removed := s.ClearTerminal(); len(removed) != 0 {
		t.Fatalf("second ClearTerminal() removed %v, want none", removed)
	}
}

// TestStoreListCache verifies that List() uses a cached sorted slice
// invalidated only on Add and ClearTerminal, and that in-place mutations
// (SetStatus, SetBytes) are visible without cache invalidation.
func TestStoreListCache(t *testing.T) {
	s := NewStore()

	// Add tasks with different creation times to verify sort order
	now := time.Now().UTC()
	t1 := &Task{ID: "1", Type: "copy", Status: StatusQueued, Created: now.Add(-2 * time.Hour)}
	t2 := &Task{ID: "2", Type: "copy", Status: StatusQueued, Created: now.Add(-1 * time.Hour)}
	t3 := &Task{ID: "3", Type: "upload", Status: StatusQueued, Created: now}

	s.Add(t1)
	s.Add(t2)
	s.Add(t3)

	// First List() populates cache
	list1 := s.List()
	if len(list1) != 3 {
		t.Fatalf("List() = %d tasks, want 3", len(list1))
	}
	// Verify sort order: oldest first
	if list1[0].ID != "1" || list1[1].ID != "2" || list1[2].ID != "3" {
		t.Fatalf("List() order = %v, want [1 2 3]", ids(list1))
	}

	// Mutate task status in-place via SetStatus
	s.SetStatus("1", StatusRunning, "")
	s.SetStatus("2", StatusFinished, "")

	// List() should reflect mutations without cache rebuild (sorted order unchanged)
	list2 := s.List()
	if list2[0].Status != StatusRunning {
		t.Fatalf("task 1 status = %v, want running", list2[0].Status)
	}
	if list2[1].Status != StatusFinished {
		t.Fatalf("task 2 status = %v, want finished", list2[1].Status)
	}
	if list2[2].Status != StatusQueued {
		t.Fatalf("task 3 status = %v, want queued", list2[2].Status)
	}

	// Add a new task - should invalidate cache and re-sort
	t0 := &Task{ID: "0", Type: "copy", Status: StatusQueued, Created: now.Add(-3 * time.Hour)}
	s.Add(t0)

	list3 := s.List()
	if len(list3) != 4 {
		t.Fatalf("List() after Add = %d tasks, want 4", len(list3))
	}
	if list3[0].ID != "0" || list3[1].ID != "1" || list3[2].ID != "2" || list3[3].ID != "3" {
		t.Fatalf("List() order after Add = %v, want [0 1 2 3]", ids(list3))
	}

	// ClearTerminal should invalidate cache
	s.ClearTerminal()

	list4 := s.List()
	if len(list4) != 3 { // tasks 0, 1, 3 are not terminal
		t.Fatalf("List() after ClearTerminal = %d tasks, want 3", len(list4))
	}
	if list4[0].ID != "0" || list4[1].ID != "1" || list4[2].ID != "3" {
		t.Fatalf("List() order after ClearTerminal = %v, want [0 1 3]", ids(list4))
	}

	// Verify returned tasks are independent copies (caller mutations don't affect store)
	// list4 order is [0, 1, 3] - task 1 is at index 1 and has Status Running
	list4[1].Status = StatusFailed
	fresh := s.List()
	if fresh[1].Status != StatusRunning {
		t.Fatalf("store task 1 status = %v, want running (caller mutation leaked)", fresh[1].Status)
	}
}

func ids(tasks []*Task) []string {
	ids := make([]string, len(tasks))
	for i, t := range tasks {
		ids[i] = t.ID
	}
	return ids
}
