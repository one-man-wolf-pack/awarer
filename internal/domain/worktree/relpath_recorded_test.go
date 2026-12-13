package worktree_test

import (
	"runtime"
	"testing"

	"awarer/internal/domain/worktree"
)

// TestParseRecordedRelPathKeepsTheRecordedSpelling pins the one grammar persisted
// paths use on every host: a canonical "/"-separated spelling is returned unchanged,
// with a backslash or a volume-like first component kept as part of a name.
func TestParseRecordedRelPathKeepsTheRecordedSpelling(t *testing.T) {
	for _, raw := range []string{`back\slash.txt`, `d\e/f`, `x\`, "C:/x", "a b/c", "a/b", ".hidden/x", "a..b/c."} {
		got, err := worktree.ParseRecordedRelPath(raw)
		if err != nil || got.String() != raw {
			t.Errorf("ParseRecordedRelPath(%q) = %q, %v; want it unchanged", raw, got, err)
		}
	}
}

// TestParseRecordedRelPathRefusesRatherThanRepairs proves a malformed or
// noncanonical stored spelling is refused, never rewritten into another path.
func TestParseRecordedRelPathRefusesRatherThanRepairs(t *testing.T) {
	for _, raw := range []string{
		"", "/", "/abs", ".", "..", "../a", "a/..", "a/../..", "a/../../b",
		"a//b", "a/./b", "./a", "a/", "a/../b", "a\x00b", "\x00",
	} {
		if got, err := worktree.ParseRecordedRelPath(raw); err == nil {
			t.Errorf("ParseRecordedRelPath(%q) = %q, want a refusal", raw, got)
		}
	}
}

// TestRecordedAndNativeParsingAgreeOnCanonicalUnixPaths keeps the two parsers aligned
// where they must be: on Unix a canonical spelling means the same thing to both.
func TestRecordedAndNativeParsingAgreeOnCanonicalUnixPaths(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the native grammar differs on Windows")
	}
	for _, raw := range []string{`back\slash.txt`, "a/b", "C:/x", "", "/abs", ".", "..", "../a"} {
		n, nerr := worktree.ParseRelPath(raw)
		r, rerr := worktree.ParseRecordedRelPath(raw)
		if (nerr == nil) != (rerr == nil) || n.String() != r.String() {
			t.Errorf("%q: native %q, %v; recorded %q, %v", raw, n, nerr, r, rerr)
		}
	}
}

// TestOperandParsingStillNormalizes is the control for command operands: the native
// parser keeps cleaning what a user typed, on every host, and on Windows still reads
// a backslash as the separator. The same spellings read from evidence are refused or
// kept exactly.
func TestOperandParsingStillNormalizes(t *testing.T) {
	for raw, want := range map[string]string{"a//b": "a/b", "a/./b": "a/b", "a/": "a", "a/../b": "b"} {
		if got, err := worktree.ParseRelPath(raw); err != nil || got.String() != want {
			t.Errorf("ParseRelPath(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
	if runtime.GOOS != "windows" {
		return
	}
	if got, err := worktree.ParseRelPath(`a\b`); err != nil || got.String() != "a/b" {
		t.Errorf("ParseRelPath(`a\\b`) = %q, %v; want a/b", got, err)
	}
	if got, err := worktree.ParseRelPath(`C:\abs`); err == nil {
		t.Errorf("ParseRelPath(`C:\\abs`) = %q, want an absolute-path rejection", got)
	}
	if got, err := worktree.ParseRecordedRelPath(`a\b`); err != nil || got.String() != `a\b` {
		t.Errorf("ParseRecordedRelPath(`a\\b`) = %q, %v; want the recorded spelling", got, err)
	}
}
