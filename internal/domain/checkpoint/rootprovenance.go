package checkpoint

import (
	"path"
	"path/filepath"
	"strings"
)

// nativeRootWellFormed is the rule for a root this host is about to record: absolute
// and clean under the host's own path syntax. Creating a checkpoint stays this strict.
func nativeRootWellFormed(root string) bool {
	return root != "" && filepath.IsAbs(root) && filepath.Clean(root) == root
}

// recordedRootWellFormed is the rule for a root read back from a retained header. The
// root is provenance: it names where the producer ran, which may have been another
// operating system, so a spelling that is absolute and clean in the producer's syntax
// is well formed even where this host cannot address it. The producers awa runs on
// spell a root in one of two syntaxes, POSIX or Windows; a root that is absolute and
// clean in neither (empty, relative, drive- or root-relative, or uncleaned) is still
// malformed. The text is never resolved, checked for existence or rewritten.
func recordedRootWellFormed(root string) bool {
	return nativeRootWellFormed(root) || posixRootWellFormed(root) || windowsRootWellFormed(root)
}

// posixRootWellFormed reports whether root is absolute and clean in POSIX syntax.
func posixRootWellFormed(root string) bool {
	return strings.HasPrefix(root, "/") && path.Clean(root) == root
}

// windowsRootWellFormed reports whether root is absolute and clean in the Windows
// syntax filepath.Abs produces there: a drive root (C:\, C:\dir) or a UNC share
// (\\host\share, \\host\share\, \\host\share\dir). A long-path root such as
// \\?\C:\dir or \\?\UNC\host\share\dir, which Windows records verbatim when --root
// is spelled that way, has the same shape with "?" in the host position. Clean means
// what Windows' filepath.Clean leaves unchanged for those forms: backslash separators
// only, no empty, "." or ".." component, and no trailing separator past the volume
// root. It validates this one recorded field; it is not a general Windows path parser.
func windowsRootWellFormed(root string) bool {
	var rest string
	switch {
	case len(root) >= 3 && isASCIILetter(root[0]) && root[1] == ':' && root[2] == '\\':
		rest = root[3:]
	case strings.HasPrefix(root, `\\`):
		host, after, ok := strings.Cut(root[2:], `\`)
		if !ok || !cleanWindowsComponent(host) {
			return false
		}
		share, tail, more := strings.Cut(after, `\`)
		if !cleanWindowsComponent(share) {
			return false
		}
		if !more || tail == "" {
			return true
		}
		rest = tail
	default:
		return false
	}
	if rest == "" {
		return true
	}
	for c := range strings.SplitSeq(rest, `\`) {
		if !cleanWindowsComponent(c) {
			return false
		}
	}
	return true
}

func cleanWindowsComponent(c string) bool {
	return c != "" && c != "." && c != ".." && !strings.Contains(c, "/")
}

func isASCIILetter(b byte) bool {
	return ('a' <= b && b <= 'z') || ('A' <= b && b <= 'Z')
}
