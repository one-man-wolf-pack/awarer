package checkpointcmd

import (
	"context"
	"errors"
	"io"
	"testing"

	"awarer/internal/domain/blob"
	"awarer/internal/domain/hashing"
)

var errShardBarrier = errors.New("syncing blob shard directory: injected failure")

// barrierFailingBlobs is the harness's blob store whose first new publication reports a
// failed post-link barrier, the way the store does: the real materialization has linked
// complete bytes at the final address, and the call still returns an error and no
// reference. The store-level witness for that barrier lives in blobstore; this one
// covers what the checkpoint does with it.
type barrierFailingBlobs struct {
	blob.Store
	failed *hashing.ContentHash
}

func (b *barrierFailingBlobs) Materialize(expected hashing.ContentHash, open func() (io.ReadCloser, error)) (blob.BlobRef, bool, error) {
	ref, wrote, err := b.Store.Materialize(expected, open)
	if err != nil || !wrote || b.failed != nil {
		return ref, wrote, err
	}
	b.failed = &expected
	return blob.BlobRef{}, false, errShardBarrier
}

// TestCheckpointDoesNotCommitPastAFailedBlobBarrier: a blob whose required barrier
// failed is not a reference the manifest may rely on, so the checkpoint fails with that
// cause, publishes no header, and leaves the prior checkpoint latest. The linked blob
// itself is not withdrawn — it may already be shared — which is the store's call, not
// a sign the barrier succeeded.
func TestCheckpointDoesNotCommitPastAFailedBlobBarrier(t *testing.T) {
	h := setup(t)
	h.writeFile(t, "base.txt", "base")
	baseline := h.run(t, Request{Config: defaultsStoring()})
	h.writeFile(t, "fresh.txt", "bytes no checkpoint has stored yet")

	blobs := &barrierFailingBlobs{Store: h.deps.Blobs}
	deps := h.deps
	deps.Blobs = blobs
	_, err := New(deps).Run(context.Background(), Request{Project: h.project, Config: defaultsStoring(), CommandCwd: h.root})
	if !errors.Is(err, errShardBarrier) {
		t.Fatalf("checkpoint err = %v, want the blob barrier failure", err)
	}
	if blobs.failed == nil {
		t.Fatal("no new blob was materialized; the witness did not reach the barrier")
	}
	h.requireOnlyCommitted(t, baseline.Header.ID)
	if has, herr := h.deps.Blobs.Has(*blobs.failed); herr != nil || !has {
		t.Fatalf("the linked blob was withdrawn after the failed barrier: has=%v err=%v", has, herr)
	}
}
