//go:build darwin || linux || freebsd

package worktreemut

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"awarer/internal/domain/restore"
)

// A Unix backslash is an ordinary filename character. Restore must act on exactly
// the recorded spelling — a leaf `a\b`, or anything under a `d\e` directory — and
// never on the slash-separated path it resembles, which these fixtures keep beside
// it with different bytes.

func (h *harness) seedCounterparts() {
	h.t.Helper()
	h.writeWorktreeFile("a/b", "slash leaf", 0o644)
	h.writeWorktreeFile("d/e/f", "slash ancestor", 0o644)
}

func (h *harness) requireCounterparts(step string) {
	h.t.Helper()
	if got := h.readFile("a/b"); got != "slash leaf" {
		h.t.Fatalf("after %s a/b = %q, want it untouched", step, got)
	}
	if got := h.readFile("d/e/f"); got != "slash ancestor" {
		h.t.Fatalf("after %s d/e/f = %q, want it untouched", step, got)
	}
}

func TestApplyCreatesReplacesAndDeletesABackslashLeaf(t *testing.T) {
	h := setup(t)
	h.seedCounterparts()

	if err := h.apply(h.staged(`a\b`, restore.AbsentNode(), h.regularNode("v1", 0o644), "v1")); err != nil {
		t.Fatalf("create `a\\b`: %v", err)
	}
	if got := h.readFile(`a\b`); got != "v1" {
		t.Errorf("`a\\b` = %q, want v1", got)
	}
	h.requireCounterparts("creating a backslash leaf")

	if err := h.apply(h.staged(`a\b`, h.regularNode("v1", 0o644), h.regularNode("v2", 0o644), "v2")); err != nil {
		t.Fatalf("replace `a\\b`: %v", err)
	}
	if got := h.readFile(`a\b`); got != "v2" {
		t.Errorf("`a\\b` = %q, want v2", got)
	}
	h.requireCounterparts("replacing a backslash leaf")

	if err := h.apply(h.staged(`a\b`, h.regularNode("v2", 0o644), restore.AbsentNode(), "")); err != nil {
		t.Fatalf("delete `a\\b`: %v", err)
	}
	if _, err := os.Lstat(h.abs(`a\b`)); !os.IsNotExist(err) {
		t.Errorf("`a\\b` survived its deletion: %v", err)
	}
	h.requireCounterparts("deleting a backslash leaf")
}

func TestApplyActsUnderABackslashAncestor(t *testing.T) {
	h := setup(t)
	h.seedCounterparts()

	// A missing backslash ancestor is created as that one directory.
	if err := h.apply(h.staged(`d\e/f`, restore.AbsentNode(), h.regularNode("under", 0o644), "under")); err != nil {
		t.Fatalf("create `d\\e/f`: %v", err)
	}
	if got := h.readFile(`d\e/f`); got != "under" {
		t.Errorf("`d\\e/f` = %q, want under", got)
	}
	if fi, err := os.Lstat(filepath.Join(h.root, `d\e`)); err != nil || !fi.IsDir() {
		t.Errorf("`d\\e` is not a directory: %v", err)
	}
	h.requireCounterparts("creating under a backslash ancestor")

	if err := h.apply(h.staged(`d\e/f`, h.regularNode("under", 0o644), restore.AbsentNode(), "")); err != nil {
		t.Fatalf("delete `d\\e/f`: %v", err)
	}
	if err := h.apply(h.staged(`d\e`, restore.DirNode(), restore.AbsentNode(), "")); err != nil {
		t.Fatalf("delete the emptied `d\\e`: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(h.root, `d\e`)); !os.IsNotExist(err) {
		t.Errorf("`d\\e` survived its deletion: %v", err)
	}
	h.requireCounterparts("deleting under a backslash ancestor")
}

func TestApplyTypeChangesABackslashLeaf(t *testing.T) {
	requireSymlinks(t)
	h := setup(t)
	h.seedCounterparts()
	h.writeWorktreeFile(`a\b`, "file", 0o644)

	if err := h.apply(h.staged(`a\b`, h.regularNode("file", 0o644), h.symlinkNode(`t\arget`), "")); err != nil {
		t.Fatalf("type-change `a\\b` to a symlink: %v", err)
	}
	if tgt, err := os.Readlink(h.abs(`a\b`)); err != nil || tgt != `t\arget` {
		t.Errorf("`a\\b` -> %q, %v; want t\\arget", tgt, err)
	}
	if err := h.apply(h.staged(`a\b`, h.symlinkNode(`t\arget`), restore.DirNode(), "")); err != nil {
		t.Fatalf("type-change `a\\b` to a directory: %v", err)
	}
	if fi, err := os.Lstat(h.abs(`a\b`)); err != nil || !fi.IsDir() {
		t.Errorf("`a\\b` is not a directory: %v", err)
	}
	h.requireCounterparts("type-changing a backslash leaf")
}

// The last-moment guards read the backslash node itself: content changed behind the
// plan is a mismatch, and a slash counterpart's bytes are not mistaken for it.
func TestApplyPreconditionsReadTheBackslashNode(t *testing.T) {
	h := setup(t)
	h.seedCounterparts()
	h.writeWorktreeFile(`a\b`, "edited behind the plan", 0o644)

	err := h.apply(h.staged(`a\b`, h.regularNode("planned", 0o644), h.regularNode("new", 0o644), "new"))
	if !errors.Is(err, restore.ErrPreconditionMismatch) {
		t.Fatalf("replace on changed content = %v, want ErrPreconditionMismatch", err)
	}
	// The counterpart holds the planned bytes, yet it is not the destination.
	h.writeWorktreeFile("a/b", "planned", 0o644)
	if err := os.Remove(h.abs(`a\b`)); err != nil {
		t.Fatal(err)
	}
	err = h.apply(h.staged(`a\b`, h.regularNode("planned", 0o644), restore.AbsentNode(), ""))
	if !errors.Is(err, restore.ErrPreconditionMismatch) {
		t.Fatalf("delete of an absent backslash file = %v, want ErrPreconditionMismatch", err)
	}
	if got := h.readFile("a/b"); got != "planned" {
		t.Errorf("a/b = %q, want it untouched", got)
	}
}

func TestApplyRefusesABackslashNamedSymlinkAncestor(t *testing.T) {
	requireSymlinks(t)
	h := setup(t)
	outside := t.TempDir()
	if err := os.Symlink(outside, h.abs(`l\k`)); err != nil {
		t.Fatalf("seed symlinked ancestor: %v", err)
	}
	err := h.apply(h.staged(`l\k/f`, restore.AbsentNode(), h.regularNode("x", 0o644), "x"))
	if !errors.Is(err, restore.ErrSymlinkAncestor) {
		t.Fatalf("write through `l\\k` = %v, want ErrSymlinkAncestor", err)
	}
	if _, serr := os.Lstat(filepath.Join(outside, "f")); !os.IsNotExist(serr) {
		t.Errorf("a write escaped through a backslash-named symlinked ancestor: %v", serr)
	}
}
