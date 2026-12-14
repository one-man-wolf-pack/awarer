package compare

import (
	"fmt"

	"awarer/internal/domain/worktree"
)

// ChangeCursor is the streaming result of comparing two states: a pull iterator
// over Changes in canonical order. It is the base contract; the materialized
// ChangeSet (CompareToChangeSet, Compare) is a convenience adapter over it.
//
// The contract mirrors worktree.ManifestCursor: Next advances and reports whether
// a change is available, Change is valid only after Next returned true, Err is
// sticky and tells a clean end of stream from an error, and Close releases the
// underlying manifest cursors and is safe to call more than once.
type ChangeCursor interface {
	Next() bool
	Change() Change
	Err() error
	Close() error
}

// CompareStream compares left (old) against right (new) by merging two canonical
// manifest cursors and returns a ChangeCursor. The base path is a sorted k=2
// merge — no maps — so memory does not scale with manifest size. Path filters are
// pushed into the merge. Rename detection is the one exception: it is a whole-set
// stage that buffers the change set to pair, capped by a bounded presentation policy
// (see renameCursor) — over the limit it skips pairing rather than grow unbounded, so
// memory stays bounded either way; --no-renames skips the stage entirely.
//
// The caller owns left and right and must not consume them elsewhere; the returned
// cursor's Close closes them, and likewise any opts.Counterparts evidence.
func CompareStream(left, right worktree.ManifestCursor, opts Options) (ChangeCursor, error) {
	return compareStreamLimited(left, right, opts, defaultRenameBufferLimit)
}

// compareStreamLimited is CompareStream parameterized by the rename buffer limit, so a
// test can drive the bounded presentation policy with a small limit. Production callers
// go through CompareStream with the default limit.
func compareStreamLimited(left, right worktree.ManifestCursor, opts Options, limit int) (ChangeCursor, error) {
	if left == nil || right == nil {
		return nil, fmt.Errorf("compare: nil manifest cursor")
	}
	base := &mergeCursor{
		left:     worktree.Ordered(left),
		right:    worktree.Ordered(right),
		filters:  opts.PathFilters,
		evidence: opts.Counterparts,
	}
	if ev := opts.Counterparts; ev != nil {
		base.lq = &sideQualifier{ev: ev.Left}
		base.rq = &sideQualifier{ev: ev.Right}
		base.interrupted = ev.interrupted
	}
	var cur ChangeCursor = base
	if opts.DetectRenames {
		var err error
		if cur, err = newRenameCursorLimited(base, limit); err != nil {
			return nil, err
		}
	}
	if base.interrupted != nil {
		cur = &interruptibleCursor{ChangeCursor: cur, interrupted: base.interrupted}
	}
	return cur, nil
}

// interruptibleCursor checks cancellation before serving each change and before
// reporting a clean end. The merge checks it only around qualification and the
// final verification, which the rename stage runs while it buffers; without this,
// a buffered delta would be served to its end after a cancellation and read as a
// complete comparison.
type interruptibleCursor struct {
	ChangeCursor
	interrupted func() error
	err         error
}

func (c *interruptibleCursor) Next() bool {
	if c.err != nil {
		return false
	}
	if c.err = c.interrupted(); c.err != nil {
		return false
	}
	if c.ChangeCursor.Next() {
		return true
	}
	if c.ChangeCursor.Err() == nil {
		c.err = c.interrupted()
	}
	return false
}

func (c *interruptibleCursor) Err() error {
	if c.err != nil {
		return c.err
	}
	return c.ChangeCursor.Err()
}

func (c *interruptibleCursor) RenameDetection() RenameDetection {
	return RenameDetectionOf(c.ChangeCursor)
}

// CompareToChangeSet drains a comparison into a materialized ChangeSet. It is the
// named bounded adapter for JSON output, tests, and small callers — its cost is
// the full set of reported changes, made explicit by the name.
func CompareToChangeSet(left, right worktree.ManifestCursor, opts Options) (ChangeSet, error) {
	cur, err := CompareStream(left, right, opts)
	if err != nil {
		return ChangeSet{}, err
	}
	return CollectChangeSet(cur)
}

// CollectChangeSet drains an open change cursor into a materialized ChangeSet and
// closes it. Like CompareToChangeSet, its cost is the full set of reported changes.
func CollectChangeSet(cur ChangeCursor) (ChangeSet, error) {
	defer func() { _ = cur.Close() }()
	// The rename-detection outcome is fixed once the cursor is open (the rename stage
	// buffers eagerly), so read it before draining.
	detection := RenameDetectionOf(cur)
	var changes []Change
	for cur.Next() {
		changes = append(changes, cur.Change())
	}
	if err := cur.Err(); err != nil {
		return ChangeSet{}, err
	}
	return ChangeSet{Changes: changes, Summary: summarize(changes), RenameDetection: detection}, nil
}

// SummarizeChanges drains an open change cursor into its Summary and closes it. It
// is the summary-only counterpart of CollectChangeSet: the same final changes fold
// through the same Summary.Add, so its counts equal a collected ChangeSet's Summary,
// but no change is retained. The cursor is drained to its end, so terminal integrity
// and cancellation checks the comparison performs at the end of the stream run before
// any count is returned; a cursor error returns zero counts, never a partial summary.
func SummarizeChanges(cur ChangeCursor) (Summary, error) {
	defer func() { _ = cur.Close() }()
	var s Summary
	for cur.Next() {
		s.Add(cur.Change())
	}
	if err := cur.Err(); err != nil {
		return Summary{}, err
	}
	return s, nil
}

// mergeCursor merges two canonical manifest cursors into a change stream. It only
// ever holds one record per side, so it adds O(1) memory regardless of manifest
// size. Without rename detection its output is already in final
// PrimaryPath-then-Status order: at any path exactly one of delete/add/present is
// emitted, and the merge advances by ascending path, so emitted changes ascend by
// PrimaryPath with no ties at a path.
//
// With counterpart evidence it also feeds each processed record to its side's proof
// and qualifies the missing side of every reported one-sided entry. Records are fed
// before path filtering, so a skipped ancestor outside the selection still bounds a
// selected descendant, and each side's proof streams are read once, in step with the
// merge. When both manifests end, the rest of every proof stream is drained so its
// integrity is verified even if the last reported change came early.
type mergeCursor struct {
	left, right worktree.ManifestCursor
	filters     []worktree.RelPath

	evidence    *CounterpartEvidence
	lq, rq      *sideQualifier
	interrupted func() error

	started    bool
	lOK, rOK   bool
	lRec, rRec worktree.ManifestRecord

	cur  Change
	err  error
	done bool
}

func (m *mergeCursor) Next() bool {
	if m.done {
		return false
	}
	if !m.started {
		m.started = true
		m.lOK = m.advance(m.left, &m.lRec)
		m.rOK = m.advance(m.right, &m.rRec)
		if m.err != nil {
			m.done = true
			return false
		}
	}

	for {
		if m.err != nil {
			m.done = true
			return false
		}
		if !m.lOK && !m.rOK {
			m.err = m.finishEvidence()
			m.done = true
			return false
		}

		var ch Change
		var changed bool
		var missing *sideQualifier
		switch {
		case !m.rOK || (m.lOK && m.lRec.Path().Less(m.rRec.Path())):
			m.noteSide(m.lq, m.lRec)
			ch, changed = deletedChange(nodeOf(m.lRec)), true
			missing = m.rq
			m.lOK = m.advance(m.left, &m.lRec)
		case !m.lOK || m.rRec.Path().Less(m.lRec.Path()):
			m.noteSide(m.rq, m.rRec)
			ch, changed = addedChange(nodeOf(m.rRec)), true
			missing = m.lq
			m.rOK = m.advance(m.right, &m.rRec)
		default: // equal paths: both present
			m.noteSide(m.lq, m.lRec)
			m.noteSide(m.rq, m.rRec)
			ch, changed = comparePresent(nodeOf(m.lRec), nodeOf(m.rRec))
			m.lOK = m.advance(m.left, &m.lRec)
			m.rOK = m.advance(m.right, &m.rRec)
		}
		if m.err != nil {
			m.done = true
			return false
		}
		if !changed {
			continue
		}
		if len(m.filters) > 0 && !matchesAny(ch, m.filters) {
			continue
		}
		if missing != nil {
			if err := m.qualify(&ch, missing); err != nil {
				m.err, m.done = err, true
				return false
			}
		}
		m.cur = ch
		return true
	}
}

// noteSide feeds a processed record to its side's proof, recording a failure on
// the merge. It is called before the side's cursor advances past the record.
func (m *mergeCursor) noteSide(q *sideQualifier, rec worktree.ManifestRecord) {
	if q == nil || m.err != nil {
		return
	}
	if err := q.note(rec); err != nil {
		m.err = err
	}
}

// qualify attaches the missing side's qualification to a one-sided change.
func (m *mergeCursor) qualify(ch *Change, missing *sideQualifier) error {
	if err := m.interrupted(); err != nil {
		return err
	}
	side := SideRight
	if missing == m.lq {
		side = SideLeft
	}
	q, err := missing.qualify(ch.PrimaryPath())
	if err != nil {
		return err
	}
	ch.Counterpart = Counterpart{Side: side, Qualification: q}
	return nil
}

// finishEvidence verifies both sides' proof streams once the merge has ended
// cleanly. A failure there makes the comparison fail rather than end as complete.
func (m *mergeCursor) finishEvidence() error {
	if m.lq == nil {
		return nil
	}
	if err := m.interrupted(); err != nil {
		return err
	}
	if err := m.lq.finish(); err != nil {
		return err
	}
	if err := m.rq.finish(); err != nil {
		return err
	}
	return m.interrupted()
}

func ComparePair(left, right worktree.ManifestRecord) (Change, bool) {
	switch {
	case left.IsZero() && right.IsZero():
		return Change{}, false
	case right.IsZero():
		return deletedChange(nodeOf(left)), true
	case left.IsZero():
		return addedChange(nodeOf(right)), true
	default:
		return comparePresent(nodeOf(left), nodeOf(right))
	}
}

// advance pulls the next record from cur into dst, recording the cursor's terminal
// error (if any) on the merge. It returns whether a record was produced.
func (m *mergeCursor) advance(cur worktree.ManifestCursor, dst *worktree.ManifestRecord) bool {
	if cur.Next() {
		*dst = cur.Record()
		return true
	}
	if err := cur.Err(); err != nil && m.err == nil {
		m.err = err
	}
	return false
}

func (m *mergeCursor) Change() Change { return m.cur }

func (m *mergeCursor) Err() error { return m.err }

func (m *mergeCursor) Close() error {
	err1 := m.left.Close()
	err2 := m.right.Close()
	// The evidence streams are closed once; the manifest cursors' Close is idempotent.
	err3 := m.evidence.Close()
	m.evidence = nil
	if err1 != nil {
		return err1
	}
	if err2 != nil {
		return err2
	}
	return err3
}

// nodeOf adapts a manifest record to the internal node shape the per-pair
// comparison helpers operate on.
func nodeOf(rec worktree.ManifestRecord) node {
	if e, ok := rec.Entry(); ok {
		return node{entry: e}
	}
	sk, _ := rec.Skipped()
	return node{skipped: true, skip: sk}
}

// sliceChangeCursor serves a precomputed, finally-ordered slice of changes as a
// ChangeCursor. It backs the rename stage, which must materialize to pair and sort.
type sliceChangeCursor struct {
	changes []Change
	i       int
	cur     Change
}

func (c *sliceChangeCursor) Next() bool {
	if c.i >= len(c.changes) {
		return false
	}
	c.cur = c.changes[c.i]
	c.i++
	return true
}

func (c *sliceChangeCursor) Change() Change { return c.cur }
func (c *sliceChangeCursor) Err() error     { return nil }
func (c *sliceChangeCursor) Close() error   { return nil }

// assert the two cursor shapes satisfy ChangeCursor.
var (
	_ ChangeCursor = (*mergeCursor)(nil)
	_ ChangeCursor = (*sliceChangeCursor)(nil)
)
