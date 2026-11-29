package checkpoint

import (
	"fmt"

	"awarer/internal/domain/hashing"
	"awarer/internal/domain/worktree"
)

// VerifiedManifest wraps a cursor over h's stored manifest so that a full drain
// re-derives every fact the header duplicates — tree hash, per-kind stats, and record
// count — and fails with ErrCorruptStore on any disagreement. Records pass through as
// they stream, so a consumer may act on them conservatively, but only a nil Err after
// the final Next certifies the manifest: a parseable stream whose content digest was
// substituted keeps its count and is caught solely by the tree-hash comparison. An
// inner terminal error is returned as is, never replaced by a reduction verdict. A
// partial read (early termination) runs no check. The cursor is closed if the
// verifier cannot be built.
func VerifiedManifest(h CheckpointHeader, hasher hashing.Hasher, cur worktree.ManifestCursor) (worktree.ManifestCursor, error) {
	reducer, err := worktree.NewTreeReducer(hasher)
	if err != nil {
		_ = cur.Close()
		return nil, err
	}
	return &verifyingCursor{
		inner:    cur,
		reducer:  reducer,
		expected: h.TreeHash,
		stats:    h.Stats,
		count:    h.RecordCount,
		id:       h.ID,
	}, nil
}

type verifyingCursor struct {
	inner    worktree.ManifestCursor
	reducer  *worktree.TreeReducer
	expected hashing.TreeHash
	stats    CheckpointStats
	count    int
	id       CheckpointID
	err      error
	done     bool
}

func (c *verifyingCursor) Next() bool {
	if c.done {
		return false
	}
	if !c.inner.Next() {
		c.done = true
		if err := c.inner.Err(); err != nil {
			c.err = err
			return false
		}
		red := c.reducer.Finish()
		switch {
		case red.Hash != c.expected:
			c.err = fmt.Errorf("%w: checkpoint %s manifest tree hash %s does not match header %s", ErrCorruptStore, c.id, red.Hash, c.expected)
		case StatsFromReduced(red.Stats) != c.stats:
			c.err = fmt.Errorf("%w: checkpoint %s manifest stats %+v do not match header %+v", ErrCorruptStore, c.id, StatsFromReduced(red.Stats), c.stats)
		case red.Count != c.count:
			c.err = fmt.Errorf("%w: checkpoint %s manifest holds %d records, header declares %d", ErrCorruptStore, c.id, red.Count, c.count)
		}
		return false
	}
	if err := c.reducer.Add(c.inner.Record()); err != nil {
		c.err = fmt.Errorf("%w: checkpoint %s: %v", ErrCorruptStore, c.id, err)
		c.done = true
		return false
	}
	return true
}

func (c *verifyingCursor) Record() worktree.ManifestRecord { return c.inner.Record() }
func (c *verifyingCursor) Err() error                      { return c.err }
func (c *verifyingCursor) Close() error                    { return c.inner.Close() }
