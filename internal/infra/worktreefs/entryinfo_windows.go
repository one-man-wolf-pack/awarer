package worktreefs

import (
	"fmt"
	"io/fs"
	"os"

	"awarer/internal/domain/worktree"
)

// fileEntryInfo returns the current metadata of a non-symlink directory entry.
//
// On Windows DirEntry.Info is the copy of size and times the directory listing
// carries, and NTFS updates that copy lazily: after a write through one name of a
// hard-linked file, the listing can keep the previous size and mtime for another
// name indefinitely. Index reuse compares exactly those fields, so a stale copy
// would republish the old hash as the current content. Lstat reads the file's own
// record without following a reparse point — the same final-component boundary
// this platform's no-follow open checks — so the signature describes the file that
// a later open will verify. An entry that is no longer a non-symlink, non-directory
// node changed during the scan.
func fileEntryInfo(rel, absPath string, _ fs.DirEntry) (fs.FileInfo, error) {
	info, err := os.Lstat(absPath)
	if err != nil {
		return nil, fmt.Errorf("stat %s: %w", absPath, err)
	}
	if info.Mode()&fs.ModeSymlink != 0 || info.IsDir() {
		return nil, fmt.Errorf("%s: %w", rel, worktree.ErrObservationChanged)
	}
	return info, nil
}
