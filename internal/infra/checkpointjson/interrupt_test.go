package checkpointjson

import (
	"awarer/internal/scantest"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"awarer/internal/domain/checkpoint"
	"awarer/internal/domain/paths"
	"awarer/internal/domain/worktree"
)

// TestPutManifestCrashAfterManifestBeforeHeaderInvisible proves an interruption
// after the manifest is written but before the header (the commit point) leaves a
// checkpoint that no reader can see, though the manifest file remains on disk.
func TestPutManifestCrashAfterManifestBeforeHeaderInvisible(t *testing.T) {
	layout := paths.New(t.TempDir())
	repo := NewRepo(layout)
	s := buildCheckpoint(t, idFrom(t, 0x5a), time.Unix(1, 0).UTC(), false)

	repo.fail = func(stage failStage) error {
		if stage == failAfterManifestBeforeHeader {
			return errors.New("boom before header")
		}
		return nil
	}
	if _, err := repo.PutManifest(context.Background(), s.build, s.stream(), scantest.FrontierStream()); err == nil {
		t.Fatalf("expected PutManifest to abort before the header")
	}

	// A fresh repo over the same dir: the id is invisible to every reader.
	fresh := NewRepo(layout)
	ids, err := fresh.ListIDs(context.Background())
	if err != nil {
		t.Fatalf("ListIDs: %v", err)
	}
	for _, id := range ids {
		if id == s.id() {
			t.Fatalf("header-less checkpoint must not be listed")
		}
	}
	if _, err := fresh.Header(s.id()); err == nil {
		t.Fatalf("Header should fail for a header-less checkpoint")
	}
	if err := readCheckpoint(fresh, s.id()); err == nil {
		t.Fatalf("Get should fail for a header-less checkpoint")
	}

	// The manifest leftover exists on disk as an invisible orphan.
	manifestPath := filepath.Join(layout.CheckpointsDir(), s.id().String(), manifestName)
	if _, err := os.Stat(manifestPath); err != nil {
		t.Fatalf("expected an orphan manifest on disk: %v", err)
	}
}

// TestPutManifestReRunWithNewIDSucceeds proves a clean checkpoint after an
// interrupted one publishes a fully visible checkpoint with no manual cleanup: the
// orphan never blocks new work (checkpoint ids are unique per checkpoint).
func TestPutManifestReRunWithNewIDSucceeds(t *testing.T) {
	layout := paths.New(t.TempDir())
	repo := NewRepo(layout)

	repo.fail = func(stage failStage) error {
		if stage == failAfterManifestBeforeHeader {
			return errors.New("boom before header")
		}
		return nil
	}
	orphan := buildCheckpoint(t, idFrom(t, 0x01), time.Unix(1, 0).UTC(), false)
	if _, err := repo.PutManifest(context.Background(), orphan.build, orphan.stream(), scantest.FrontierStream()); err == nil {
		t.Fatalf("expected first PutManifest to abort")
	}

	repo.fail = nil
	good := buildCheckpoint(t, idFrom(t, 0x02), time.Unix(2, 0).UTC(), false)
	if _, err := repo.PutManifest(context.Background(), good.build, good.stream(), scantest.FrontierStream()); err != nil {
		t.Fatalf("re-run PutManifest: %v", err)
	}

	fresh := NewRepo(layout)
	if err := readCheckpoint(fresh, good.id()); err != nil {
		t.Fatalf("Get(good): %v", err)
	}
	if err := readCheckpoint(fresh, orphan.id()); err == nil {
		t.Fatalf("orphan checkpoint must remain invisible")
	}
	assertNotListed(t, fresh, orphan.id())
}

func assertNotListed(t *testing.T, repo *Repo, id checkpoint.CheckpointID) {
	t.Helper()
	ids, err := repo.ListIDs(context.Background())
	if err != nil {
		t.Fatalf("ListIDs: %v", err)
	}
	for _, got := range ids {
		if got == id {
			t.Fatalf("id %s should not be listed", id)
		}
	}
}

// cancelAtEndManifest and cancelAtEndFrontier wrap a stream so the operation is
// cancelled the moment the stream reports its clean end: every record has been written
// and only the remaining payload and the header stand between it and publication.
type cancelAtEndManifest struct {
	worktree.ManifestStream
	cancel context.CancelFunc
}

func (s cancelAtEndManifest) Open(ctx context.Context) (worktree.ManifestCursor, error) {
	cur, err := s.ManifestStream.Open(ctx)
	return cancelAtEndManifestCursor{cur, s.cancel}, err
}

type cancelAtEndManifestCursor struct {
	worktree.ManifestCursor
	cancel context.CancelFunc
}

func (c cancelAtEndManifestCursor) Next() bool {
	if c.ManifestCursor.Next() {
		return true
	}
	c.cancel()
	return false
}

type cancelAtEndFrontier struct {
	worktree.FrontierStream
	cancel context.CancelFunc
}

func (s cancelAtEndFrontier) Open(ctx context.Context) (worktree.FrontierCursor, error) {
	cur, err := s.FrontierStream.Open(ctx)
	return cancelAtEndFrontierCursor{cur, s.cancel}, err
}

type cancelAtEndFrontierCursor struct {
	worktree.FrontierCursor
	cancel context.CancelFunc
}

func (c cancelAtEndFrontierCursor) Next() bool {
	if c.FrontierCursor.Next() {
		return true
	}
	c.cancel()
	return false
}

// TestPutManifestInterruptedBeforeTheHeaderPublishesNoHeader cancels at the end of the
// last manifest record and at the end of the frontier. Both payloads complete cleanly,
// so only the check at the commit point can stop it: no header is published, the
// cancellation is returned as such rather than as store corruption, and the payloads are
// the same invisible remnant any failed write leaves.
func TestPutManifestInterruptedBeforeTheHeaderPublishesNoHeader(t *testing.T) {
	for _, stage := range []string{"manifest end", "frontier end"} {
		t.Run(stage, func(t *testing.T) {
			layout := paths.New(t.TempDir())
			repo := NewRepo(layout)
			s := buildCheckpoint(t, idFrom(t, 0x6b), time.Unix(1, 0).UTC(), false)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			manifest := s.stream()
			frontier := scantest.FrontierStream()
			if stage == "manifest end" {
				manifest = cancelAtEndManifest{manifest, cancel}
			} else {
				frontier = cancelAtEndFrontier{frontier, cancel}
			}

			_, err := repo.PutManifest(ctx, s.build, manifest, frontier)
			if !errors.Is(err, context.Canceled) || errors.Is(err, checkpoint.ErrCorruptStore) {
				t.Fatalf("err = %v, want context.Canceled and no corruption", err)
			}
			dir := filepath.Join(layout.CheckpointsDir(), s.id().String())
			if _, err := os.Lstat(filepath.Join(dir, headerName)); !os.IsNotExist(err) {
				t.Fatalf("header published after the interrupt (lstat: %v)", err)
			}
			for _, name := range []string{manifestName, frontierName} {
				if _, err := os.Lstat(filepath.Join(dir, name)); err != nil {
					t.Fatalf("the completed %s is missing, so the witness never reached the commit point: %v", name, err)
				}
			}
			assertNotListed(t, NewRepo(layout), s.id())
		})
	}
}
