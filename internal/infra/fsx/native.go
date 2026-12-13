package fsx

import (
	"io"
	"os"
)

// NativeFS is the worktree side of the package's two name rules. The package-level
// operations serve awa's managed store, whose components it mints itself and which
// refuse a backslash on every platform. A worktree holds whatever names its platform
// allows, so the same root-anchored, no-follow operations are offered here under the
// host's own separator rule (checkNativeRel and checkNativeName): on Unix a backslash
// is an ordinary character of the one component that holds it, and on Windows, where
// it is the separator, it is refused exactly as the store rule refuses it.
//
// Only the name rule differs. Every operation runs the same traversal and the same
// descriptor-relative primitives as its package-level counterpart, so confinement,
// symlink refusal and error classification are identical, and "/" remains the only
// separator a relative path is split on. A Native operation never makes a store path
// acceptable to the store operations, and a store caller has no reason to use it.
type NativeFS struct{}

// Native is the worktree name rule's entry point: fsx.Native.OpenNoFollowAt(...).
var Native NativeFS

// CheckRel reports whether rel is a path the native operations accept on this host,
// without touching the filesystem. A caller holding a recorded path asks it before
// planning work on that path, so a spelling the host cannot address — a Unix
// backslash read on Windows — is refused up front rather than at the mutation.
func (NativeFS) CheckRel(rel string) error { return checkNativeRel(rel) }

// CheckName is CheckRel for a single name, such as a directory listing returns.
func (NativeFS) CheckName(name string) error { return checkNativeName(name) }

// OpenNoFollowAt is the package-level OpenNoFollowAt under the native name rule.
func (NativeFS) OpenNoFollowAt(root, rel string) (*os.File, error) {
	if err := checkNativeRel(rel); err != nil {
		return nil, err
	}
	return openNoFollowAt(root, rel)
}

// StatNoFollowAt is the package-level StatNoFollowAt under the native name rule.
func (NativeFS) StatNoFollowAt(root, rel string) error {
	if err := checkNativeRel(rel); err != nil {
		return err
	}
	return statNoFollowAt(root, rel)
}

// OpenParentDirNoFollow is the package-level OpenParentDirNoFollow under the native
// name rule. The whole of rel is checked, leaf included, because the caller is about
// to act on that leaf inside the returned directory.
func (NativeFS) OpenParentDirNoFollow(root, rel string) (*os.File, error) {
	if err := checkNativeRel(rel); err != nil {
		return nil, err
	}
	return openParentDirNoFollow(root, rel)
}

// MkdirParentAllNoFollow is the package-level MkdirParentAllNoFollow under the native
// name rule, checking the whole of rel as OpenParentDirNoFollow does.
func (NativeFS) MkdirParentAllNoFollow(root, rel string, perm os.FileMode) (*os.File, error) {
	if err := checkNativeRel(rel); err != nil {
		return nil, err
	}
	return mkdirParentAllNoFollow(root, rel, perm)
}

// MkdirAllAt is the package-level MkdirAllAt under the native name rule.
func (NativeFS) MkdirAllAt(dir *os.File, relDir string, perm os.FileMode) (*os.File, error) {
	if err := checkNativeRel(relDir); err != nil {
		return nil, err
	}
	return mkdirAllAt(dir, relDir, perm)
}

// LstatAt is the package-level LstatAt under the native name rule.
func (NativeFS) LstatAt(dir *os.File, name string) (os.FileMode, int64, error) {
	if err := checkNativeName(name); err != nil {
		return 0, 0, err
	}
	return lstatAt(dir, name)
}

// OpenFileAt is the package-level OpenFileAt under the native name rule.
func (NativeFS) OpenFileAt(dir *os.File, name string) (*os.File, error) {
	if err := checkNativeName(name); err != nil {
		return nil, err
	}
	return openFileAt(dir, name)
}

// ReadlinkAt is the package-level ReadlinkAt under the native name rule.
func (NativeFS) ReadlinkAt(dir *os.File, name string) (string, error) {
	if err := checkNativeName(name); err != nil {
		return "", err
	}
	return readlinkAt(dir, name)
}

// RemoveAt is the package-level RemoveAt under the native name rule.
func (NativeFS) RemoveAt(dir *os.File, name string) error {
	if err := checkNativeName(name); err != nil {
		return err
	}
	return removeAt(dir, name)
}

// RemoveDirAt is the package-level RemoveDirAt under the native name rule.
func (NativeFS) RemoveDirAt(dir *os.File, name string) error {
	if err := checkNativeName(name); err != nil {
		return err
	}
	return removeDirAt(dir, name)
}

// ReplaceFileAt is the package-level ReplaceFileAt under the native name rule.
func (NativeFS) ReplaceFileAt(dir *os.File, name string, perm os.FileMode, write func(io.Writer) error, verify func(io.Reader) error) error {
	if err := checkNativeName(name); err != nil {
		return err
	}
	return replaceFileAt(dir, name, perm, write, verify)
}

// ReplaceSymlinkAt is the package-level ReplaceSymlinkAt under the native name rule.
func (NativeFS) ReplaceSymlinkAt(dir *os.File, name, target string) error {
	if err := checkNativeName(name); err != nil {
		return err
	}
	return replaceSymlinkAt(dir, name, target)
}
