package restore

import (
	"context"
	"os"
	"runtime"
	"testing"

	"awarer/internal/domain/checkpoint"
	domrestore "awarer/internal/domain/restore"
	"awarer/internal/domain/worktree"
	"awarer/internal/infra/checkpointjson"
)

// These tests witness two guards at the place that owns them, each with a control that
// shows the same setup proceeds once the guarded fact is absent — so a refusal here is
// the guard's, not a later write failing or an earlier phase having already stopped.

// countingApplierFactory wraps the production applier and counts how often the commit
// was reached: factory constructions (apply got past planning) and Apply calls (the
// commit asked to mutate a path).
type applierCounts struct{ built, applied int }

func countingApplierFactory(h *harness, n *applierCounts) func(domrestore.OperationID) (Applier, error) {
	real := h.applierFactory()
	return func(id domrestore.OperationID) (Applier, error) {
		a, err := real(id)
		if err != nil {
			return nil, err
		}
		n.built++
		return &countingApplier{Applier: a, n: n}, nil
	}
}

type countingApplier struct {
	Applier
	n *applierCounts
}

func (a *countingApplier) Apply(ctx context.Context, op domrestore.StagedOperation) domrestore.MutationResult {
	a.n.applied++
	return a.Applier.Apply(ctx, op)
}

// unknownCoverageRepo serves checkpoints as a predecessor without path coverage: the
// manifest and its positive entries are intact, but nothing proves a missing path
// absent.
type unknownCoverageRepo struct{ checkpoint.Repository }

func (unknownCoverageRepo) Coverage(checkpoint.CheckpointID) (worktree.Coverage, error) {
	return worktree.UnknownCoverage(), nil
}

// TestUnprovedSourceAbsenceBlocksTheDeletionAtPlanning drives the plan's absence verdict
// for a path that exists now and that the source does not record. Under the same scan
// policy the deletion is otherwise ready — the control proves it — so the only thing
// standing between it and an apply that destroys unobserved data is that verdict.
func TestUnprovedSourceAbsenceBlocksTheDeletionAtPlanning(t *testing.T) {
	cases := []struct {
		name    string
		prepare func(h *harness) (refTok, path string)
		reason  domrestore.Reason
	}{
		{
			name: "a source without coverage",
			prepare: func(h *harness) (string, string) {
				h.write("keep.txt", "kept\n")
				id := h.checkpointNow(h.cfg)
				h.write("created.txt", "written after the checkpoint\n")
				h.svc.deps.Resolver = h.resolverWith(unknownCoverageRepo{checkpointjson.NewRepo(h.layout)})
				return id.String(), "created.txt"
			},
			reason: domrestore.ReasonAbsenceUnproved,
		},
		{
			name: "a directory-only rule that never looked at a file of that name",
			prepare: func(h *harness) (string, string) {
				h.write(".awaignore", "/kind-boundary/\n")
				h.write("kind-boundary/child", "hidden\n")
				id := h.checkpointNow(h.cfg)
				if err := os.RemoveAll(h.abs("kind-boundary")); err != nil {
					t.Fatal(err)
				}
				h.write("kind-boundary", "an admitted file at the same spelling\n")
				return id.String(), "kind-boundary"
			},
			reason: domrestore.ReasonIgnoredBoundary,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := setup(t)
			refTok, path := tc.prepare(h)
			before := h.read(path)
			var n applierCounts
			h.svc.deps.Appliers = countingApplierFactory(h, &n)

			preview := h.run(t, refTok, h.selection(path), false)
			c := preview.Result.Counts()
			if c.DeleteFile != 0 || c.Blocked != 1 {
				t.Fatalf("preview counts = %+v, want the deletion blocked and none ready", c)
			}
			if !preview.Result.Boundary().PolicyCompatible {
				t.Fatal("the source's policy is incompatible; the policy guard, not the absence verdict, would refuse")
			}
			requireFailure(t, preview.Result, path, tc.reason)

			res := h.run(t, refTok, h.selection(path), true)
			if got := res.Result.Outcome(); got != domrestore.OutcomeRefused {
				t.Fatalf("apply outcome = %s (%v), want a refusal from the plan", got, res.Result.Reasons())
			}
			requireFailure(t, res.Result, path, tc.reason)
			if n.built != 0 || n.applied != 0 {
				t.Errorf("the apply reached the commit (%d applier(s), %d Apply call(s)); the plan must refuse first", n.built, n.applied)
			}
			if got := h.read(path); got != before {
				t.Errorf("%s = %q, want it untouched", path, got)
			}
			if got := h.recoveryRecords(t); got != 0 {
				t.Errorf("a plan refusal published %d recovery observation(s)", got)
			}
		})
	}

	t.Run("control: recorded coverage proves the same deletion", func(t *testing.T) {
		h := setup(t)
		h.write("keep.txt", "kept\n")
		id := h.checkpointNow(h.cfg)
		h.write("created.txt", "written after the checkpoint\n")

		preview := h.run(t, id.String(), h.selection("created.txt"), false)
		if c := preview.Result.Counts(); c.DeleteFile != 1 || c.Unavailable() != 0 {
			t.Fatalf("preview counts = %+v, want one ready deletion", c)
		}
		res := h.run(t, id.String(), h.selection("created.txt"), true)
		if got := res.Result.Outcome(); got != domrestore.OutcomeApplied {
			t.Fatalf("apply outcome = %s (%v), want applied", got, res.Result.Reasons())
		}
		if h.exists("created.txt") {
			t.Error("a proved deletion left the file in place")
		}
	})
}

// TestRevalidationRefusesADestinationThatBecameFollowedOrUnreadable changes the selected
// destination between the recovery publication and the re-observation. The
// re-observation must call that a changed precondition and stop before the commit asks
// for a single mutation.
//
// Each case is one only the guard on an unusable re-observed entry catches:
//
//   - followed: the selected file is moved behind a directory link with its bytes and
//     mode unchanged, so the re-observed node equals the planned one. Without the guard
//     the commit would proceed and the applier's no-follow descent would stop at the
//     link as symlink-ancestor — at the final write rather than at revalidation.
//   - unreadable: a create was planned into an absent destination, and an unreadable
//     file appears there. The re-observation records it as a skipped entry, which has
//     no node state; read as a node it is indistinguishable from the planned absence,
//     so ordinary state comparison would approve the plan and only the applier's
//     per-path check would stop the create.
func TestRevalidationRefusesADestinationThatBecameFollowedOrUnreadable(t *testing.T) {
	cases := []struct {
		name   string
		follow bool
		// prepare records the source, leaves the worktree in its planned state, and
		// returns the source id and the selected path.
		prepare func(h *harness) (string, string)
		change  func(t *testing.T, h *harness)
	}{
		{
			name:   "now reached through a symlink",
			follow: true,
			prepare: func(h *harness) (string, string) {
				h.write("d/x.txt", "one\n")
				id := h.checkpointNow(h.cfg)
				h.write("d/x.txt", "one changed\n")
				return id.String(), "d/x.txt"
			},
			change: func(t *testing.T, h *harness) {
				if err := os.Rename(h.abs("d"), h.abs("real")); err != nil {
					t.Fatalf("rename: %v", err)
				}
				if err := os.Symlink("real", h.abs("d")); err != nil {
					t.Skipf("symlinks unavailable: %v", err)
				}
			},
		},
		{
			name: "an unreadable entry appeared where a create was planned",
			prepare: func(h *harness) (string, string) {
				h.write("d/keep.txt", "kept\n")
				h.write("d/new.txt", "reviewed\n")
				id := h.checkpointNow(h.cfg)
				h.remove("d/new.txt")
				return id.String(), "d/new.txt"
			},
			change: func(t *testing.T, h *harness) {
				if runtime.GOOS == "windows" {
					t.Skip("Windows has no unreadable mode bits")
				}
				if os.Geteuid() == 0 {
					t.Skip("root reads a mode-000 file")
				}
				h.write("d/new.txt", "someone else's bytes\n")
				if err := os.Chmod(h.abs("d/new.txt"), 0o000); err != nil {
					t.Fatalf("chmod: %v", err)
				}
				t.Cleanup(func() { _ = os.Chmod(h.abs("d/new.txt"), 0o644) })
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := setup(t)
			h.cfg.Scope.FollowSymlinks = tc.follow
			id, path := tc.prepare(h)

			var n applierCounts
			h.svc.deps.Appliers = countingApplierFactory(h, &n)
			// The hook runs on the test goroutine, so a Skip inside the change ends the test.
			h.svc.deps.Recovery = &afterPublishHook{inner: h.recov, after: func() { tc.change(t, h) }}

			res := h.run(t, id, h.selection(path), true)
			if got := res.Result.Outcome(); got != domrestore.OutcomeConflict {
				t.Fatalf("outcome = %s (%v; failures %+v), want a conflict before any write", got, res.Result.Reasons(), res.Result.Failures())
			}
			if reasons := res.Result.Reasons(); len(reasons) != 1 || reasons[0] != domrestore.ReasonPreconditionMismatch {
				t.Errorf("reasons = %v, want exactly precondition-mismatch from revalidation", reasons)
			}
			requireFailure(t, res.Result, path, domrestore.ReasonPreconditionMismatch)
			if n.built != 1 || n.applied != 0 {
				t.Errorf("applier built %d time(s) with %d Apply call(s), want staging only and no mutation request", n.built, n.applied)
			}
			if got := h.recoveryRecords(t); got != 0 {
				t.Errorf("%d recovery observation(s) survived a conflict that wrote nothing", got)
			}
			if !res.Result.Recovery().IsZero() {
				t.Error("the conflict reported a recovery observation")
			}
		})
	}
}
