package fsx

import (
	"path/filepath"
	"strings"
)

// nativeNameProblem reports why Windows cannot address name as an ordinary file name,
// or "" when it can. filepath.Localize is the maintained check for the separator,
// colon, NUL and reserved device names; the remaining Win32 rules — the other
// forbidden characters, control characters, and the trailing dot or space the
// platform silently drops, which would reach a different name — are checked here.
func nativeNameProblem(name string) string {
	switch {
	case strings.ContainsRune(name, '\\'):
		return "contains a backslash, which separates paths on Windows"
	case strings.ContainsRune(name, ':'):
		return "contains a colon, which names a drive or stream on Windows"
	}
	for _, r := range name {
		switch {
		case r < 0x20:
			return "contains a control character, which Windows does not allow in a name"
		case strings.ContainsRune(`<>"|?*`, r):
			return "contains " + string(r) + ", which Windows does not allow in a name"
		}
	}
	if strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		return "ends in a dot or space, which Windows drops from a name"
	}
	if _, err := filepath.Localize(name); err != nil {
		return "is a reserved Windows device name"
	}
	return ""
}
