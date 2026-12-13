// Package worktree is the pure domain model for a scanned working tree.
//
// It owns the value objects the scanner produces — normalized paths, file
// kinds, stat signatures, entries, skipped inputs, scan identity and results —
// and the canonical, deterministic tree-hash construction. It also declares the
// ports (Walker, Hasher consumers, Index) the application scanner depends on, so
// the filesystem, hashing library, and SQLite index are all injected rather than
// imported. The package performs no I/O.
package worktree

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"
)

// RelPath is a project-relative path normalized to forward slashes with case
// preserved exactly. It never escapes the project root and is never absolute, so
// downstream code can treat it as a safe key and sort it deterministically.
type RelPath struct {
	p string
}

// ParseRelPath normalizes and validates a project-relative path. It accepts
// either OS-native or slash separators, rejects absolute paths, the root itself
// ("." or ""), and any path that escapes the root via "..". Case is preserved.
//
// It is for native spellings — command operands and paths the walker derived from
// the host's own listing. A path read back from retained evidence goes through
// ParseRecordedRelPath instead, which never applies the host's separator.
func ParseRelPath(raw string) (RelPath, error) {
	if raw == "" {
		return RelPath{}, fmt.Errorf("invalid path: empty")
	}
	if filepath.IsAbs(raw) || strings.HasPrefix(raw, "/") {
		return RelPath{}, fmt.Errorf("invalid path %q: must be relative to the project root", raw)
	}
	clean := filepath.ToSlash(filepath.Clean(filepath.ToSlash(raw)))
	if clean == "." || clean == "" {
		return RelPath{}, fmt.Errorf("invalid path %q: must name an entry below the root", raw)
	}
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return RelPath{}, fmt.Errorf("invalid path %q: must not escape the project root", raw)
	}
	return RelPath{p: clean}, nil
}

// ParseRecordedRelPath validates a path read from retained evidence — a manifest,
// skipped, traversal, frontier, recovery or spooled path field — exactly as written.
// Persisted paths are canonical slash-separated spellings on every platform, so it
// rewrites nothing: a canonical path is returned unchanged and anything else — empty,
// absolute, NUL-bearing, an empty, "." or ".." component, a root escape — is refused
// rather than repaired. A backslash a Unix producer recorded stays part of its
// component, and a leading volume-like component is a name, whatever the reading host.
// Whether the host can address the spelling is decided where it would be acted on.
func ParseRecordedRelPath(raw string) (RelPath, error) {
	switch {
	case raw == "":
		return RelPath{}, fmt.Errorf("invalid path: empty")
	case strings.ContainsRune(raw, 0):
		return RelPath{}, fmt.Errorf("invalid path %q: must not contain NUL", raw)
	case strings.HasPrefix(raw, "/"):
		return RelPath{}, fmt.Errorf("invalid path %q: must be relative to the project root", raw)
	}
	clean := path.Clean(raw)
	switch {
	case clean == ".":
		return RelPath{}, fmt.Errorf("invalid path %q: must name an entry below the root", raw)
	case clean == ".." || strings.HasPrefix(clean, "../"):
		return RelPath{}, fmt.Errorf("invalid path %q: must not escape the project root", raw)
	case clean != raw:
		return RelPath{}, fmt.Errorf("invalid path %q: not canonical (want %q)", raw, clean)
	}
	return RelPath{p: raw}, nil
}

// String returns the normalized slash-separated path.
func (r RelPath) String() string { return r.p }

// IsZero reports whether r is the zero (unset) path.
func (r RelPath) IsZero() bool { return r.p == "" }

// Less orders paths by their raw UTF-8 bytes, giving a stable total order
// independent of filesystem walk order. The tree hash relies on this.
func (r RelPath) Less(other RelPath) bool { return r.p < other.p }

// Equal reports byte-for-byte path equality (case-sensitive).
func (r RelPath) Equal(other RelPath) bool { return r.p == other.p }
