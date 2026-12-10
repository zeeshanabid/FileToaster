package preview

import (
	"testing"
)

func TestRegistryIssueAndGet(t *testing.T) {
	r := NewRegistry()

	token := r.Issue("/some/path", KindLocal)
	if token == "" {
		t.Fatal("expected non-empty token")
	}

	path, kind, ok := r.Get(token)
	if !ok {
		t.Fatal("Get failed for valid token")
	}
	if path != "/some/path" {
		t.Fatalf("path = %q, want %q", path, "/some/path")
	}
	if kind != KindLocal {
		t.Fatalf("kind = %q, want %q", kind, KindLocal)
	}

	// Getting again should work (tokens are not consumed)
	path, kind, ok = r.Get(token)
	if !ok {
		t.Fatal("second Get should succeed")
	}
	if path != "/some/path" {
		t.Fatalf("path = %q, want %q", path, "/some/path")
	}
	if kind != KindLocal {
		t.Fatalf("kind = %q, want %q", kind, KindLocal)
	}
}

func TestRegistryDelete(t *testing.T) {
	r := NewRegistry()

	token := r.Issue("/path1", KindLocal)
	path, _, ok := r.Get(token)
	if !ok || path != "/path1" {
		t.Fatal("token not found before delete")
	}

	r.Delete(token)

	_, _, ok = r.Get(token)
	if ok {
		t.Fatal("token should be deleted")
	}

	// Delete again should be idempotent
	r.Delete(token)
}

func TestRegistrySweep(t *testing.T) {
	r := NewRegistry()

	// Manually add an entry with old timestamp by using a short maxAge
	token1 := r.Issue("/path1", KindLocal)
	token2 := r.Issue("/path2", KindS3)

	// Sweep with 0 maxAge is no-op
	dropped := r.Sweep(0)
	if dropped != 0 {
		t.Fatalf("Sweep(0) dropped %d, want 0", dropped)
	}

	// Both tokens should still be there
	_, _, ok1 := r.Get(token1)
	_, _, ok2 := r.Get(token2)
	if !ok1 || !ok2 {
		t.Fatal("tokens were swept incorrectly")
	}
}

func TestRegistryConcurrent(t *testing.T) {
	r := NewRegistry()

	done := make(chan struct{})
	for i := 0; i < 100; i++ {
		go func() {
			for j := 0; j < 10; j++ {
				token := r.Issue("/path", KindLocal)
				r.Get(token)
				r.Delete(token)
			}
			done <- struct{}{}
		}()
	}
	for i := 0; i < 100; i++ {
		<-done
	}
}

func TestRegistrySize(t *testing.T) {
	r := NewRegistry()

	if r.Size() != 0 {
		t.Fatal("initial size should be 0")
	}

	t1 := r.Issue("/a", KindLocal)
	if r.Size() != 1 {
		t.Fatalf("size = %d, want 1", r.Size())
	}

	t2 := r.Issue("/b", KindS3)
	if r.Size() != 2 {
		t.Fatalf("size = %d, want 2", r.Size())
	}

	r.Delete(t1)
	if r.Size() != 1 {
		t.Fatalf("size = %d, want 1", r.Size())
	}

	r.Delete(t2)
	if r.Size() != 0 {
		t.Fatalf("size = %d, want 0", r.Size())
	}
}
