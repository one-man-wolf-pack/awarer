package checkpointcmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"awarer/internal/domain/blob"
	"awarer/internal/domain/checkpoint"
	"awarer/internal/domain/hashing"
	"awarer/internal/domain/worktree"
)

// cancellingBlobs is the harness's blob store with a stage hook: the at-th
// materialization runs normally and then cancels the operation, standing in for an
// interrupt that arrives while the post-scan stream is being written. calls counts
// every materialization, so a witness can tell the stream stopped from one that kept
// writing after the interrupt.
type cancellingBlobs struct {
	blob.Store
	at, calls int
	cancel    context.CancelFunc
}

func (b *cancellingBlobs) Materialize(expected hashing.ContentHash, open func() (io.ReadCloser, error)) (blob.BlobRef, bool, error) {
	b.calls++
	ref, wrote, err := b.Store.Materialize(expected, open)
	if b.calls == b.at {
		b.cancel()
	}
	return ref, wrote, err
}

// cancellingGit cancels the operation from the git capture, which runs once the scan has
// completed and before the manifest stream is opened.
type cancellingGit struct{ cancel context.CancelFunc }

func (g cancellingGit) Capture(context.Context) (*checkpoint.GitMetadata, bool, error) {
	g.cancel()
	return nil, false, nil
}

// cancelAfterPublish is the repository with the interrupt arriving just after the
// header was published: the commit has already won.
type cancelAfterPublish struct {
	checkpoint.Repository
	cancel context.CancelFunc
}

func (r cancelAfterPublish) PutManifest(ctx context.Context, build checkpoint.CheckpointBuild, m worktree.ManifestStream, f worktree.FrontierStream) (checkpoint.CheckpointHeader, error) {
	h, err := r.Repository.PutManifest(ctx, build, m, f)
	r.cancel()
	return h, err
}

func (h *harness) committedIDs(t *testing.T) []checkpoint.CheckpointID {
	t.Helper()
	ids, err := h.checkpoints.ListIDs(context.Background())
	if err != nil {
		t.Fatalf("ListIDs: %v", err)
	}
	return ids
}

// requireOnlyCommitted asserts the interrupted checkpoint left no discoverable record:
// the committed set is exactly want (so latest has not moved), and no other checkpoint
// directory holds a header or a published manifest a reader could take for a whole one.
func (h *harness) requireOnlyCommitted(t *testing.T, want ...checkpoint.CheckpointID) {
	t.Helper()
	if got := h.committedIDs(t); !slices.Equal(got, want) {
		t.Fatalf("committed checkpoints = %v, want %v", got, want)
	}
	dirs, err := os.ReadDir(filepath.Join(h.root, ".awa", "checkpoints"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	for _, d := range dirs {
		if slices.ContainsFunc(want, func(id checkpoint.CheckpointID) bool { return id.String() == d.Name() }) {
			continue
		}
		for _, name := range []string{"header.json", "manifest.jsonl"} {
			if _, err := os.Lstat(filepath.Join(h.root, ".awa", "checkpoints", d.Name(), name)); err == nil {
				t.Errorf("interrupted checkpoint %s published %s", d.Name(), name)
			}
		}
	}
}

// requireInterrupted asserts err is the cancellation and not a store-corruption
// diagnosis the CLI would turn into exit 5.
func requireInterrupted(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if errors.Is(err, checkpoint.ErrCorruptStore) || errors.Is(err, blob.ErrCorruptBlob) {
		t.Fatalf("err = %v classified as store corruption", err)
	}
}

// TestCheckpointInterruptedDuringMaterializationPublishesNothing interrupts the
// post-scan stream at its first blob, possibly one the baseline already stored, and at
// its last, a fresh one after which only the end of the stream remains. Materialization
// stops at the interrupt — no blob is written after it — and neither a header nor a
// manifest is published, so the prior checkpoint stays latest.
func TestCheckpointInterruptedDuringMaterializationPublishesNothing(t *testing.T) {
	for _, stage := range []string{"first", "last"} {
		t.Run("after the "+stage+" blob", func(t *testing.T) {
			h := setup(t)
			h.writeFile(t, "base.txt", "base")
			baseline := h.run(t, Request{Config: defaultsStoring()})
			if err := os.Remove(filepath.Join(h.root, "base.txt")); err != nil {
				t.Fatal(err)
			}
			for i := range 6 {
				h.writeFile(t, fmt.Sprintf("f%d.txt", i), fmt.Sprintf("fresh %d", i))
			}
			// The last stage is the scan's final blob-intent record: every blob is then
			// stored and only the end of the stream, the frontier and the header remain.
			at := 1
			if stage == "last" {
				at = 0
				for _, e := range scannedEntries(t, h.scan(t, defaultsStoring())) {
					if e.Kind == worktree.KindRegular && e.Storage == worktree.StorageBlob {
						at++
					}
				}
			}

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			blobs := &cancellingBlobs{Store: h.deps.Blobs, at: at, cancel: cancel}
			deps := h.deps
			deps.Blobs = blobs
			_, err := New(deps).Run(ctx, Request{Project: h.project, Config: defaultsStoring(), CommandCwd: h.root})
			requireInterrupted(t, err)
			if blobs.calls != at {
				t.Fatalf("materialized %d blobs, want the stream to stop at the interrupt after %d", blobs.calls, at)
			}
			h.requireOnlyCommitted(t, baseline.Header.ID)
		})
	}
}

// TestCheckpointInterruptedWhileReusingBlobsPublishesNothing: every blob is already
// stored, so no content source is opened at all; the interrupt is still observed at the
// next record rather than only where bytes are read.
func TestCheckpointInterruptedWhileReusingBlobsPublishesNothing(t *testing.T) {
	h := setup(t)
	for i := range 4 {
		h.writeFile(t, fmt.Sprintf("f%d.txt", i), fmt.Sprintf("kept %d", i))
	}
	baseline := h.run(t, Request{Config: defaultsStoring()})
	h.content.paths = nil

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	blobs := &cancellingBlobs{Store: h.deps.Blobs, at: 1, cancel: cancel}
	deps := h.deps
	deps.Blobs = blobs
	_, err := New(deps).Run(ctx, Request{Project: h.project, Config: defaultsStoring(), CommandCwd: h.root})
	requireInterrupted(t, err)
	if blobs.calls != 1 {
		t.Fatalf("materialized %d blobs after the interrupt at the first reused one", blobs.calls)
	}
	if len(h.content.paths) != 0 {
		t.Fatalf("a reused blob opened its source %v; the witness would not isolate the record boundary", h.content.paths)
	}
	h.requireOnlyCommitted(t, baseline.Header.ID)
}

// TestHashOnlyCheckpointInterruptedAfterScanPublishesNothing: with byte capture off no
// blob is materialized, so the interrupt — arriving after the scan completed — can only
// be caught by the stream itself.
func TestHashOnlyCheckpointInterruptedAfterScanPublishesNothing(t *testing.T) {
	h := setup(t)
	for i := range 3 {
		h.writeFile(t, fmt.Sprintf("f%d.txt", i), fmt.Sprintf("hashed %d", i))
	}
	cfg := defaultsStoring()
	cfg.Checkpoint.StoreFileContents = false

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	blobs := &cancellingBlobs{Store: h.deps.Blobs, cancel: func() {}}
	deps := h.deps
	deps.Blobs, deps.Git = blobs, cancellingGit{cancel: cancel}
	_, err := New(deps).Run(ctx, Request{Project: h.project, Config: cfg, CommandCwd: h.root})
	requireInterrupted(t, err)
	if blobs.calls != 0 {
		t.Fatalf("hash-only checkpoint materialized %d blobs", blobs.calls)
	}
	h.requireOnlyCommitted(t)
}

// TestCheckpointInterruptedAfterPublicationStaysPublished: an interrupt that arrives
// once the header is published does not undo or hide the checkpoint; the run reports it
// as the success it was.
func TestCheckpointInterruptedAfterPublicationStaysPublished(t *testing.T) {
	h := setup(t)
	h.writeFile(t, "a.txt", "published")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	deps := h.deps
	deps.Checkpoints = cancelAfterPublish{Repository: h.deps.Checkpoints, cancel: cancel}
	res, err := New(deps).Run(ctx, Request{Project: h.project, Config: defaultsStoring(), CommandCwd: h.root})
	if err != nil {
		t.Fatalf("checkpoint whose header won the race: %v", err)
	}
	if ctx.Err() == nil {
		t.Fatal("the interrupt never arrived")
	}
	h.requireOnlyCommitted(t, res.Header.ID)
}
