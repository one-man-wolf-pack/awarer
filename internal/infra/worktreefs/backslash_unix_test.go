//go:build darwin || linux || freebsd

package worktreefs_test

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"awarer/internal/domain/config"
	"awarer/internal/domain/paths"
	"awarer/internal/domain/worktree"
	"awarer/internal/infra/worktreefs"
)

// TestWalkReadsBackslashNamesExactly is the walker-to-open boundary for a Unix name
// holding a backslash: the walk records the listed spelling, and both its own opener
// and a later ContentReader reopen that spelling — a leaf and a file under a
// backslash-named directory — rather than refusing it or reading the slash-separated
// look-alike kept beside it.
func TestWalkReadsBackslashNamesExactly(t *testing.T) {
	root := t.TempDir()
	want := map[string]string{
		`back\slash.txt`: "backslash leaf",
		"back/slash.txt": "slash leaf",
		`d\e/f`:          "backslash ancestor",
		"d/e/f":          "slash ancestor",
		"plain.txt":      "ordinary",
	}
	for rel, content := range want {
		writeFile(t, root, rel, content)
	}

	nodes := map[string]worktree.Node{}
	err := worktreefs.New().Walk(context.Background(), paths.New(root), config.Defaults().HistoryScanScope(), func(n worktree.Node) error {
		if n.Kind == worktree.KindRegular {
			nodes[n.Path.String()] = n
		}
		return nil
	}, nil)
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	reader := worktreefs.NewContentReader(root)
	for rel, content := range want {
		n, ok := nodes[rel]
		if !ok {
			t.Errorf("walk did not record %q (got %v)", rel, keys(nodes))
			continue
		}
		if got := readAll(t, n.Open); got != content {
			t.Errorf("walk opener for %q read %q, want %q", rel, got, content)
		}
		if got := readAll(t, func() (io.ReadCloser, error) { return reader.Open(n.Path, n.Stat) }); got != content {
			t.Errorf("ContentReader for %q read %q, want %q", rel, got, content)
		}
	}
	if len(nodes) != len(want) {
		t.Errorf("walk recorded %v, want exactly %d files", keys(nodes), len(want))
	}
}

// TestBackslashReadKeepsAncestorSwapDetection proves the native reopen still refuses an
// ancestor swapped to a symlink after the walk, for a backslash-named ancestor.
func TestBackslashReadKeepsAncestorSwapDetection(t *testing.T) {
	requireSymlinks(t)
	root := t.TempDir()
	writeFile(t, root, `d\e/f`, "payload")
	var node worktree.Node
	err := worktreefs.New().Walk(context.Background(), paths.New(root), config.Defaults().HistoryScanScope(), func(n worktree.Node) error {
		if n.Path.String() == `d\e/f` {
			node = n
		}
		return nil
	}, nil)
	if err != nil || node.Open == nil {
		t.Fatalf("Walk: %v (node found: %v)", err, node.Open != nil)
	}
	outside := t.TempDir()
	if err := os.Link(filepath.Join(root, `d\e`, "f"), filepath.Join(outside, "f")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(root, `d\e`)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, `d\e`)); err != nil {
		t.Fatal(err)
	}
	rc, err := node.Open()
	if err == nil {
		_ = rc.Close()
	}
	if !errors.Is(err, worktree.ErrObservationChanged) {
		t.Fatalf("open after swapping `d\\e` to a symlink = %v, want ErrObservationChanged", err)
	}
}

func readAll(t *testing.T, open func() (io.ReadCloser, error)) string {
	t.Helper()
	rc, err := open()
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = rc.Close() }()
	b, err := io.ReadAll(rc)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func keys(m map[string]worktree.Node) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
