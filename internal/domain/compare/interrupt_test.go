package compare_test

import (
	"context"
	"errors"
	"testing"

	"awarer/internal/domain/compare"
	"awarer/internal/domain/worktree"
	"awarer/internal/scantest"
)

// interruptFixture is a qualified comparison with a rename pair, a modify, an add
// and a delete whose cancellation the test controls through cancelled.
func interruptFixture(t *testing.T, opts compare.Options, limit int, cancelled *bool) compare.ChangeCursor {
	t.Helper()
	left := scantest.CanonicalCursor([]worktree.Entry{
		reg(t, "gone", hexA), reg(t, "mod", hexB), reg(t, "old-name", hexC),
	}, nil)
	right := scantest.CanonicalCursor([]worktree.Entry{
		reg(t, "mod", hexA), reg(t, "new", hexB), reg(t, "new-name", hexC),
	}, nil)
	opts.Counterparts = &compare.CounterpartEvidence{
		Left:  evidence(t, worktree.UnknownCoverage(), nil),
		Right: evidence(t, worktree.UnknownCoverage(), nil),
		Interrupted: func() error {
			if *cancelled {
				return context.Canceled
			}
			return nil
		},
	}
	cur, err := compare.CompareStreamLimited(left, right, opts, limit)
	if err != nil {
		t.Fatalf("CompareStreamLimited: %v", err)
	}
	return cur
}

var interruptModes = []struct {
	name    string
	opts    compare.Options
	limit   int
	applied bool
}{
	{"buffered-renames", compare.Options{DetectRenames: true}, compare.DefaultRenameBufferLimit, true},
	{"over-rename-limit", compare.Options{DetectRenames: true}, 1, false},
	{"no-renames", compare.Options{}, compare.DefaultRenameBufferLimit, false},
}

// TestCancellationAfterBufferedPairingStopsTheStream proves a cancellation that
// arrives after the rename stage has buffered (and verified) the delta still stops
// the stream: before the first served change, between changes, and after the last
// change but before the clean end, the cursor fails with the cancellation rather
// than ending as a complete comparison. The rename-detection outcome stays visible.
func TestCancellationAfterBufferedPairingStopsTheStream(t *testing.T) {
	for _, m := range interruptModes {
		t.Run(m.name, func(t *testing.T) {
			var never bool
			full, err := compare.CollectChangeSet(interruptFixture(t, m.opts, m.limit, &never))
			if err != nil {
				t.Fatalf("uncancelled: %v", err)
			}
			if full.RenameDetection.Applied != m.applied || len(full.Changes) < 3 {
				t.Fatalf("uncancelled = %+v", full)
			}
			n := len(full.Changes)
			for _, after := range []int{0, 1, n} {
				cancelled := false
				cur := interruptFixture(t, m.opts, m.limit, &cancelled)
				if got := compare.RenameDetectionOf(cur); got != full.RenameDetection {
					t.Fatalf("rename detection %+v, want %+v", got, full.RenameDetection)
				}
				served := 0
				for served < after && cur.Next() {
					served++
				}
				cancelled = true
				if cur.Next() {
					t.Fatalf("cancel after %d: served another change %+v", after, cur.Change())
				}
				if !errors.Is(cur.Err(), context.Canceled) {
					t.Fatalf("cancel after %d of %d: err = %v, want context.Canceled", after, n, cur.Err())
				}
				_ = cur.Close()
			}
		})
	}
}

// TestSummarizeChangesFailsWhenCancelledAfterTheLastChange proves the count-only
// reduction publishes no counts when cancellation lands right after the last
// buffered change has been served.
func TestSummarizeChangesFailsWhenCancelledAfterTheLastChange(t *testing.T) {
	for _, m := range interruptModes {
		t.Run(m.name, func(t *testing.T) {
			var never bool
			full, err := compare.CollectChangeSet(interruptFixture(t, m.opts, m.limit, &never))
			if err != nil {
				t.Fatalf("uncancelled: %v", err)
			}
			cancelled := false
			cur := &cancelAfter{
				ChangeCursor: interruptFixture(t, m.opts, m.limit, &cancelled),
				n:            len(full.Changes),
				cancelled:    &cancelled,
			}
			sum, err := compare.SummarizeChanges(cur)
			if !errors.Is(err, context.Canceled) || sum != (compare.Summary{}) {
				t.Fatalf("summary %+v, err %v; want no counts and context.Canceled", sum, err)
			}
			if cur.served != len(full.Changes) {
				t.Fatalf("served %d of %d changes before the cancellation", cur.served, len(full.Changes))
			}
		})
	}
}

// cancelAfter cancels once the wrapped cursor has served n changes.
type cancelAfter struct {
	compare.ChangeCursor
	n, served int
	cancelled *bool
}

func (c *cancelAfter) Next() bool {
	if !c.ChangeCursor.Next() {
		return false
	}
	c.served++
	if c.served == c.n {
		*c.cancelled = true
	}
	return true
}
