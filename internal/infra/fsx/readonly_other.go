//go:build !windows

package fsx

import "os"

// ReplaceRefusedByMode is false off Windows: a rename replaces the directory entry,
// and the replaced file's own permission bits do not take part in that decision.
func (NativeFS) ReplaceRefusedByMode(os.FileMode) bool { return false }
