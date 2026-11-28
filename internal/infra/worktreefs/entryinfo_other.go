//go:build !windows

package worktreefs

import (
	"fmt"
	"io/fs"
)

// fileEntryInfo returns the current metadata of a non-symlink directory entry. On
// Unix DirEntry.Info is a fresh lstat of the entry, so it already describes the
// file rather than a directory listing's copy.
func fileEntryInfo(_, absPath string, d fs.DirEntry) (fs.FileInfo, error) {
	info, err := d.Info()
	if err != nil {
		return nil, fmt.Errorf("stat %s: %w", absPath, err)
	}
	return info, nil
}
