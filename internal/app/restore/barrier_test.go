package restore

import (
	"context"
	"errors"
	"io"
	"testing"

	"awarer/internal/domain/blob"
	"awarer/internal/domain/hashing"
	domrestore "awarer/internal/domain/restore"
	"awarer/internal/domain/worktree"
)

var errRecoveryBarrier = errors.New("injected recovery publication barrier failure")

// barrierFailingRecovery reports a recovery publication whose required barrier failed
// after the record became visible, the way the store does: the real record was
// published and rolled back, and the caller gets the cause and no observation. The
// store-level witnesses for those barriers live in restorestore; this one covers what
// apply does with the failure.
type barrierFailingRecovery struct {
	domrestore.RecoveryRepository
	published bool
}

func (r *barrierFailingRecovery) Publish(ctx context.Context, b domrestore.RecoveryBuild, m worktree.ManifestStream, s domrestore.CoveredScopeStream) (domrestore.RecoveryObservation, error) {
	if _, err := r.RecoveryRepository.Publish(ctx, b, m, s); err != nil {
		return domrestore.RecoveryObservation{}, err
	}
	r.published = true
	return domrestore.RecoveryObservation{}, errors.Join(errRecoveryBarrier, r.Delete(b.ID))
}

// barrierFailingBlobs reports a failed post-link barrier for the first newly stored
// blob, after the real materialization linked it, the way the blob store does.
type barrierFailingBlobs struct {
	blob.Store
	failed bool
}

func (b *barrierFailingBlobs) Materialize(expected hashing.ContentHash, open func() (io.ReadCloser, error)) (blob.BlobRef, bool, error) {
	ref, wrote, err := b.Store.Materialize(expected, open)
	if err != nil || !wrote || b.failed {
		return ref, wrote, err
	}
	b.failed = true
	return blob.BlobRef{}, false, errRecoveryBarrier
}

// TestApplyStopsBeforeMutationWhenRecoveryEvidenceIsNotDurable: the recovery
// observation's barriers gate the first worktree write. Whether the barrier that failed
// was the recovery record's own or the capture of the bytes undo would need, apply
// returns that cause, changes no worktree path, and names no recovery observation.
func TestApplyStopsBeforeMutationWhenRecoveryEvidenceIsNotDurable(t *testing.T) {
	for _, tc := range []struct {
		name    string
		install func(h *harness) (reached func() bool)
	}{
		{name: "recovery record barrier", install: func(h *harness) func() bool {
			r := &barrierFailingRecovery{RecoveryRepository: h.recov}
			h.svc.deps.Recovery = r
			return func() bool { return r.published }
		}},
		{name: "captured blob barrier", install: func(h *harness) func() bool {
			b := &barrierFailingBlobs{Store: h.blobs}
			h.svc.deps.Blobs = b
			return func() bool { return b.failed }
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := setup(t)
			h.write("a.txt", "one")
			id := h.checkpointNow(h.cfg)
			h.write("a.txt", "one changed")
			h.write("created.txt", "not in the checkpoint")
			reached := tc.install(h)

			res, err := h.applyErr(context.Background(), id.String(), h.selection())
			if !errors.Is(err, errRecoveryBarrier) {
				t.Fatalf("apply err = %v, want the barrier failure", err)
			}
			if !reached() {
				t.Fatal("the failing barrier was never reached; the witness proves nothing")
			}
			if got := h.read("a.txt"); got != "one changed" {
				t.Errorf("apply replaced a.txt with %q behind non-durable recovery evidence", got)
			}
			if !h.exists("created.txt") {
				t.Error("apply deleted created.txt behind non-durable recovery evidence")
			}
			if res.RecoveryRef != "" || !res.Result.Recovery().IsZero() {
				t.Errorf("a failed recovery barrier reported recovery observation %q", res.RecoveryRef)
			}
			if got := h.recoveryRecords(t); got != 0 {
				t.Errorf("%d recovery observation(s) survived the failed barrier", got)
			}
		})
	}
}
