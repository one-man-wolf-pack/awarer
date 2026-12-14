package restorestore

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"awarer/internal/domain/restore"
	"awarer/internal/domain/worktree"
	"awarer/internal/infra/fsx"
	"awarer/internal/scantest"
)

var errBarrier = errors.New("injected directory sync failure")

// failBarrier makes Publish's named directory barrier fail after the real barrier has
// run, once check confirms the state it guards exists. Every other barrier is the
// production one.
func (h *harness) failBarrier(t *testing.T, want syncBarrier, check func(dir *os.File)) *int {
	t.Helper()
	calls := 0
	h.repo.syncDir = func(b syncBarrier, dir *os.File) error {
		if err := fsx.SyncDir(dir); err != nil {
			t.Fatalf("real %s barrier: %v", b, err)
		}
		if b != want {
			return nil
		}
		calls++
		check(dir)
		return errBarrier
	}
	return &calls
}

func (h *harness) publishFixture(id restore.OperationID) (restore.RecoveryObservation, error) {
	h.t.Helper()
	entries := []worktree.Entry{h.entry("generated/client/openapi.json", 1)}
	scope := newPathScope(h.t, h.relPath("generated/client/openapi.json"))
	return h.repo.Publish(context.Background(), h.build(id), scantest.CanonicalStream(entries, nil), scope)
}

// requireNoRecord asserts nothing a reader could take for the record survives: not at
// its address, not staged, and not through the store.
func (h *harness) requireNoRecord(t *testing.T, id restore.OperationID) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(h.layout.RestoresDir(), id.String())); !os.IsNotExist(err) {
		t.Errorf("a record directory survived the failed barrier: %v", err)
	}
	if staged, err := os.ReadDir(filepath.Join(h.layout.RestoresDir(), tmpDirName)); err == nil && len(staged) != 0 {
		t.Errorf("staged artifacts survived the failed barrier: %v", staged)
	}
	if _, err := h.repo.Get(id); !errors.Is(err, restore.ErrRecoveryNotFound) {
		t.Errorf("Get after the failed barrier = %v, want ErrRecoveryNotFound", err)
	}
}

// TestPublishStagedBarrierFailurePublishesNothing: the staged directory is flushed
// before it is renamed into place. That barrier runs once the staged metadata — the
// commit point — exists, and its failure returns the cause before any rename.
func TestPublishStagedBarrierFailurePublishesNothing(t *testing.T) {
	h := setup(t)
	id := h.id(1)
	calls := h.failBarrier(t, syncStaged, func(dir *os.File) {
		if _, _, err := fsx.LstatAt(dir, metaName); err != nil {
			t.Fatalf("staged barrier ran before the staged metadata existed: %v", err)
		}
	})
	rec, err := h.publishFixture(id)
	if !errors.Is(err, errBarrier) {
		t.Fatalf("Publish err = %v, want the staged barrier failure", err)
	}
	if *calls != 1 {
		t.Fatalf("staged barrier ran %d times, want 1", *calls)
	}
	if !rec.ID().IsZero() {
		t.Fatalf("a failed barrier returned recovery observation %s", rec.ID())
	}
	h.requireNoRecord(t, id)
}

// TestPublishDestinationBarrierFailureRollsTheRecordBack: the restores directory is
// flushed after the rename made the record visible. Its failure must not hand the
// caller an observation id — apply would mutate the worktree behind undo evidence a
// crash could erase — and the record, owned by this operation alone, is rolled back.
func TestPublishDestinationBarrierFailureRollsTheRecordBack(t *testing.T) {
	h := setup(t)
	id := h.id(1)
	calls := h.failBarrier(t, syncPublished, func(dir *os.File) {
		if _, _, err := fsx.LstatAt(dir, id.String()); err != nil {
			t.Fatalf("destination barrier ran before the record was renamed into place: %v", err)
		}
	})
	rec, err := h.publishFixture(id)
	if !errors.Is(err, errBarrier) {
		t.Fatalf("Publish err = %v, want the destination barrier failure", err)
	}
	if *calls != 1 {
		t.Fatalf("destination barrier ran %d times, want 1", *calls)
	}
	if !rec.ID().IsZero() {
		t.Fatalf("a failed barrier returned recovery observation %s", rec.ID())
	}
	h.requireNoRecord(t, id)
}
