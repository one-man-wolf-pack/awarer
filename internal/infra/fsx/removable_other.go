//go:build !windows

package fsx

import "os"

// OpenRemovableNoFollowAt is OpenNoFollowAt. On these platforms an open handle never
// prevents another process from unlinking the file it names, so a reader that must
// tolerate concurrent removal needs nothing beyond the ordinary no-follow open.
func OpenRemovableNoFollowAt(root, rel string) (*os.File, error) {
	return OpenNoFollowAt(root, rel)
}

// renameReplacingReaders is RenameAt: a Unix rename already replaces a name while
// readers hold the old file open.
func renameReplacingReaders(dir *os.File, oldName string, newDir *os.File, newName string) error {
	return RenameAt(dir, oldName, newDir, newName)
}
