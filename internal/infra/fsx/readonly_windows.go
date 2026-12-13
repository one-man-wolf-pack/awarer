package fsx

import "os"

// ReplaceRefusedByMode reports whether this host refuses to replace an existing
// regular file whose observed permission bits are perm by renaming another node over
// it. On Windows the bits come from the read-only attribute — Go reports 0444 for a
// file that carries it — and a rename onto such a file fails with access denied, so a
// planner that already holds the observed mode can name the obstacle before any write.
//
// It is a fact about the read-only attribute only, not an ACL assessment: an ACL, a
// sharing violation or another process can still refuse the write later, and that
// remains an apply-time failure. Removing such a file is not refused here, because the
// standard library's removal clears the attribute itself.
func (NativeFS) ReplaceRefusedByMode(perm os.FileMode) bool {
	return perm&0o200 == 0
}
