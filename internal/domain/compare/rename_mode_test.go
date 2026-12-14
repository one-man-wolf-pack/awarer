package compare_test

import (
	"errors"
	"fmt"
	"testing"

	"awarer/internal/domain/compare"
	"awarer/internal/domain/worktree"
	"awarer/internal/scantest"
)

// TestRenameCarriesRecordedModes proves the rename pairing keeps each paired entry's
// recorded mode and its presence: a rename plus chmod reports the change, an
// unchanged-mode rename does not, and a symlink rename carries no mode rather than
// 0000. Pairing, the single rename count and the metadata-only content fact are
// unchanged, and the no-renames control reports the same modes on its delete and add.
func TestRenameCarriesRecordedModes(t *testing.T) {
	left := func() worktree.ManifestCursor {
		return scantest.CanonicalCursor([]worktree.Entry{
			regularMode(t, "keep-old.sh", hexB, 0o644),
			symlink(t, "link-old", "./target"),
			regularMode(t, "run-old.sh", hexA, 0o644),
		}, nil)
	}
	right := func() worktree.ManifestCursor {
		return scantest.CanonicalCursor([]worktree.Entry{
			regularMode(t, "keep-new.sh", hexB, 0o644),
			symlink(t, "link-new", "./target"),
			regularMode(t, "run-new.sh", hexA, 0o755),
		}, nil)
	}

	cs := changeSet(t, left(), right(), compare.Options{DetectRenames: true})
	if cs.Summary != (compare.Summary{Renamed: 3}) {
		t.Fatalf("summary = %+v, want exactly three renames", cs.Summary)
	}
	byNew := map[string]compare.Change{}
	for _, c := range cs.Changes {
		if c.Status != compare.Renamed {
			t.Fatalf("unexpected change %+v", c)
		}
		if c.ContentDiffAvailable {
			t.Errorf("%s: a rename of identical content must stay metadata-only", c.NewPath)
		}
		byNew[c.NewPath.String()] = c
	}

	chmod := byNew["run-new.sh"]
	if chmod.OldPath.String() != "run-old.sh" {
		t.Fatalf("paired %q -> run-new.sh, want run-old.sh", chmod.OldPath)
	}
	if !chmod.OldModeSet || !chmod.NewModeSet || chmod.OldMode != 0o644 || chmod.NewMode != 0o755 {
		t.Errorf("rename+chmod modes = %04o(%v) -> %04o(%v), want 0644 -> 0755",
			chmod.OldMode, chmod.OldModeSet, chmod.NewMode, chmod.NewModeSet)
	}
	if !chmod.ModeChanged() {
		t.Error("rename+chmod must report a mode change")
	}

	same := byNew["keep-new.sh"]
	if !same.OldModeSet || !same.NewModeSet || same.OldMode != 0o644 || same.NewMode != 0o644 || same.ModeChanged() {
		t.Errorf("unchanged-mode rename = %+v, want both 0644 and no mode change", same)
	}

	link := byNew["link-new"]
	if link.OldModeSet || link.NewModeSet || link.ModeChanged() {
		t.Errorf("symlink rename must carry no recorded mode, got %+v", link)
	}

	// No renames: the same entries stay delete+add, each with its own recorded mode,
	// which is exactly what the pairing combined.
	plain := changeSet(t, left(), right(), compare.Options{})
	if plain.Summary != (compare.Summary{Added: 3, Deleted: 3}) {
		t.Fatalf("no-renames summary = %+v", plain.Summary)
	}
	for _, c := range plain.Changes {
		switch c.PrimaryPath().String() {
		case "run-old.sh":
			if !c.OldModeSet || c.OldMode != 0o644 || c.NewModeSet {
				t.Errorf("delete modes = %+v", c)
			}
		case "run-new.sh":
			if !c.NewModeSet || c.NewMode != 0o755 || c.OldModeSet {
				t.Errorf("add modes = %+v", c)
			}
		}
	}
}

// mixedFixture is a comparison with every status: modifies, a type change, a skip
// transition, plain adds and deletes, and two rename pairs. Each call returns fresh
// cursors.
func mixedFixture(t *testing.T) (worktree.ManifestCursor, worktree.ManifestCursor) {
	t.Helper()
	var l, r []worktree.Entry
	var ls, rs []worktree.SkippedInput
	for i := range 6 {
		l = append(l, regular(t, fmt.Sprintf("m%d.go", i), hexA, worktree.StorageBlob))
		r = append(r, regular(t, fmt.Sprintf("m%d.go", i), hexB, worktree.StorageBlob))
	}
	l = append(l,
		regular(t, "gone.txt", hexC, worktree.StorageHashOnly),
		regularMode(t, "rn-old.sh", "4444444444444444444444444444444444444444444444444444444444444444", 0o644),
		symlink(t, "lnk-old", "./t"),
		regular(t, "kind", hexA, worktree.StorageBlob),
		regular(t, "unread.bin", hexB, worktree.StorageBlob),
	)
	r = append(r,
		regular(t, "fresh.txt", hexB, worktree.StorageBlob),
		regularMode(t, "rn-new.sh", "4444444444444444444444444444444444444444444444444444444444444444", 0o755),
		symlink(t, "lnk-new", "./t"),
		dir(t, "kind"),
	)
	rs = append(rs, worktree.SkippedInput{Path: relPath(t, "unread.bin"), Kind: worktree.KindRegular, Reason: worktree.ReasonReadError})
	return scantest.CanonicalCursor(l, ls), scantest.CanonicalCursor(r, rs)
}

// TestSummarizeChangesMatchesCollectedSummary proves the stream reduction agrees with
// the collected change set on the same fixture, with rename pairing applied, without
// it, and past the rename buffer limit (where the stream is served unpaired).
func TestSummarizeChangesMatchesCollectedSummary(t *testing.T) {
	cases := []struct {
		name  string
		opts  compare.Options
		limit int
	}{
		{"renames", compare.Options{DetectRenames: true}, compare.DefaultRenameBufferLimit},
		{"no-renames", compare.Options{}, compare.DefaultRenameBufferLimit},
		{"over-rename-limit", compare.Options{DetectRenames: true}, 3},
		{"filtered", compare.Options{DetectRenames: true, PathFilters: []worktree.RelPath{relPath(t, "m1.go"), relPath(t, "rn-new.sh")}}, compare.DefaultRenameBufferLimit},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l, r := mixedFixture(t)
			cur, err := compare.CompareStreamLimited(l, r, tc.opts, tc.limit)
			if err != nil {
				t.Fatalf("CompareStreamLimited: %v", err)
			}
			collected, err := compare.CollectChangeSet(cur)
			if err != nil {
				t.Fatalf("CollectChangeSet: %v", err)
			}

			l, r = mixedFixture(t)
			cur, err = compare.CompareStreamLimited(l, r, tc.opts, tc.limit)
			if err != nil {
				t.Fatalf("CompareStreamLimited: %v", err)
			}
			sum, err := compare.SummarizeChanges(cur)
			if err != nil {
				t.Fatalf("SummarizeChanges: %v", err)
			}
			if sum != collected.Summary || sum.Total() != len(collected.Changes) {
				t.Errorf("reduced %+v, collected %+v over %d changes", sum, collected.Summary, len(collected.Changes))
			}
			if sum.Total() == 0 {
				t.Fatal("fixture produced no changes")
			}
		})
	}

	// The fixture must actually cover every status and both rename outcomes, or the
	// parity above proves less than it claims.
	l, r := mixedFixture(t)
	all := changeSet(t, l, r, compare.Options{DetectRenames: true})
	if s := all.Summary; s.Added == 0 || s.Deleted == 0 || s.Modified == 0 || s.Renamed != 2 || s.TypeChanged == 0 || s.Skipped == 0 {
		t.Fatalf("fixture summary %+v does not cover every status", s)
	}
	l, r = mixedFixture(t)
	cur, err := compare.CompareStreamLimited(l, r, compare.Options{DetectRenames: true}, 3)
	if err != nil {
		t.Fatal(err)
	}
	over, err := compare.CollectChangeSet(cur)
	if err != nil {
		t.Fatal(err)
	}
	if over.RenameDetection.Applied || over.Summary.Renamed != 0 {
		t.Fatalf("limit 3 must leave pairing unapplied, got %+v %+v", over.RenameDetection, over.Summary)
	}
}

// failingCursor yields some changes, then fails.
type failingCursor struct {
	n      int
	closed bool
	err    error
}

func (c *failingCursor) Next() bool {
	if c.n == 0 {
		c.err = errors.New("verification failed at end of stream")
		return false
	}
	c.n--
	return true
}
func (c *failingCursor) Change() compare.Change { return compare.Change{Status: compare.Added} }
func (c *failingCursor) Err() error             { return c.err }
func (c *failingCursor) Close() error           { c.closed = true; return nil }

// TestSummarizeChangesPropagatesTerminalError proves a stream that fails after
// yielding changes publishes no counts and is still closed.
func TestSummarizeChangesPropagatesTerminalError(t *testing.T) {
	cur := &failingCursor{n: 3}
	sum, err := compare.SummarizeChanges(cur)
	if err == nil {
		t.Fatal("want the terminal error")
	}
	if sum != (compare.Summary{}) {
		t.Errorf("a failed stream published counts %+v", sum)
	}
	if !cur.closed {
		t.Error("cursor not closed")
	}
}
