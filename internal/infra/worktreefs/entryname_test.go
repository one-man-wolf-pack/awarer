package worktreefs

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"awarer/internal/domain/config"
	"awarer/internal/domain/paths"
	"awarer/internal/domain/worktree"
)

// The walk applies the native name rule to an entry it selected before anything uses
// that name. A host's own listings rarely return a name its rule refuses, so these
// fixtures stand in a rule refusing the ordinary name "bad" and prove the ordering:
// the scan stops naming the entry, and nothing is recorded under it.

func refuseBad(t *testing.T) {
	t.Helper()
	prev := nativeEntryCheck
	nativeEntryCheck = func(name string) error {
		if name == "bad" {
			return errors.New("refused by the test rule")
		}
		return prev(name)
	}
	t.Cleanup(func() { nativeEntryCheck = prev })
}

func writeEntry(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func requireSymlinkSupport(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if os.Getenv("AWA_REQUIRE_SYMLINK_TESTS") != "" {
			t.Fatalf("symlink coverage is required, but this platform will not create one: %v", err)
		}
		t.Skipf("this platform will not create a symlink: %v", err)
	}
}

// walkFor runs a full walk and returns the recorded node paths, the frontier, and the
// walk's error.
func walkFor(t *testing.T, root string, cfg config.Config) (nodes []string, frontier []string, err error) {
	t.Helper()
	err = New().Walk(context.Background(), paths.New(root), cfg.HistoryScanScope(), func(n worktree.Node) error {
		nodes = append(nodes, n.Path.String())
		return nil
	}, func(r worktree.FrontierRecord) error {
		frontier = append(frontier, r.Path.String())
		return nil
	})
	return nodes, frontier, err
}

func requireRefusal(t *testing.T, err error, nodes []string, rel string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), `"`+rel+`"`) {
		t.Fatalf("walk err = %v, want a refusal naming %q", err, rel)
	}
	for _, n := range nodes {
		if n == rel || strings.HasPrefix(n, rel+"/") {
			t.Errorf("the walk recorded %q under a refused name", n)
		}
	}
}

func TestWalkRefusesASelectedNameBeforeUsingIt(t *testing.T) {
	refuseBad(t)

	t.Run("a directory, before its ignore files or children", func(t *testing.T) {
		root := t.TempDir()
		writeEntry(t, root, "bad/.awaignore", "x\n")
		writeEntry(t, root, "bad/child.txt", "c")
		nodes, _, err := walkFor(t, root, config.Defaults())
		requireRefusal(t, err, nodes, "bad")
	})
	t.Run("a regular file, before its metadata", func(t *testing.T) {
		root := t.TempDir()
		writeEntry(t, root, "bad", "f")
		nodes, _, err := walkFor(t, root, config.Defaults())
		requireRefusal(t, err, nodes, "bad")
	})
	t.Run("a symlink, before it is resolved", func(t *testing.T) {
		root := t.TempDir()
		writeEntry(t, root, "target.txt", "t")
		requireSymlinkSupport(t, "target.txt", filepath.Join(root, "bad"))
		cfg := config.Defaults()
		cfg.Scope.FollowSymlinks = true
		nodes, _, err := walkFor(t, root, cfg)
		requireRefusal(t, err, nodes, "bad")
	})
	t.Run("a child reached through a followed directory link", func(t *testing.T) {
		root := t.TempDir()
		writeEntry(t, root, ".awaignore", "real/\n")
		writeEntry(t, root, "real/bad", "f")
		requireSymlinkSupport(t, "real", filepath.Join(root, "link"))
		cfg := config.Defaults()
		cfg.Scope.FollowSymlinks = true
		nodes, _, err := walkFor(t, root, cfg)
		requireRefusal(t, err, nodes, "link/bad")
	})
	t.Run("an excluded name never reaches the check", func(t *testing.T) {
		root := t.TempDir()
		writeEntry(t, root, ".awaignore", "bad\n")
		writeEntry(t, root, "bad", "f")
		writeEntry(t, root, "ok.txt", "o")
		nodes, frontier, err := walkFor(t, root, config.Defaults())
		if err != nil {
			t.Fatalf("walk with the name excluded: %v", err)
		}
		if !contains(frontier, "bad") || contains(nodes, "bad") || !contains(nodes, "ok.txt") {
			t.Errorf("nodes %v frontier %v: want bad omitted and ok.txt observed", nodes, frontier)
		}
	})
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// fakeEntry is a directory entry carrying only a listed name and type, standing in for
// a name Windows listings can return but ordinary APIs cannot create.
type fakeEntry struct {
	name string
	mode fs.FileMode
}

func (e fakeEntry) Name() string               { return e.name }
func (e fakeEntry) IsDir() bool                { return e.mode.IsDir() }
func (e fakeEntry) Type() fs.FileMode          { return e.mode.Type() }
func (e fakeEntry) Info() (fs.FileInfo, error) { return nil, errors.New("fakeEntry has no metadata") }

// TestWalkRefusesWindowsUnaddressableListedNames drives the real Windows rule through
// the walk's entry handling with listed names the platform would resolve elsewhere.
// None of them exists: a refusal before any name-based use is the only way to pass,
// since a metadata lookup or descent would fail differently or reach another entry.
func TestWalkRefusesWindowsUnaddressableListedNames(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the real rule refuses these names only on Windows")
	}
	root := t.TempDir()
	scope := config.Defaults().HistoryScanScope()
	eng, err := newIgnoreEngine(scope.ExcludeRules(), scope.UseGitignore, scope.UseAwaignore, nil)
	if err != nil {
		t.Fatal(err)
	}
	st := &walk{
		ctx: context.Background(), root: root, realRoot: root, eng: eng,
		inc: newIncludeFilter(scope.CanonicalInclude()), protected: protectedNames(), scope: scope,
		visit: func(n worktree.Node) error {
			t.Errorf("visited %q", n.Path)
			return nil
		},
		omit: func(worktree.FrontierRecord) error { return nil },
	}
	if err := eng.loadDirAt(root, ""); err != nil {
		t.Fatal(err)
	}
	for _, e := range []fakeEntry{
		{"CON", fs.ModeDir}, {"trail.", 0}, {"trail ", fs.ModeDir}, {"a?b", fs.ModeSymlink}, {"NUL", 0},
	} {
		err := st.base(filepath.Join(root, e.name), e, nil)
		if err == nil || !strings.Contains(err.Error(), "cannot observe") || !strings.Contains(err.Error(), e.name) {
			t.Errorf("base(%q) = %v, want the native-name refusal", e.name, err)
		}
	}
}

// TestClassifyRootFileChecksTheNameAfterExclusion keeps the single-entry answer in
// step with the walk: an excluded name yields nothing and is never checked, and a
// selected one is refused before it is recorded.
func TestClassifyRootFileChecksTheNameAfterExclusion(t *testing.T) {
	refuseBad(t)
	root := t.TempDir()
	writeEntry(t, root, "bad", "f")
	scope := config.Defaults().HistoryScanScope()
	var seen []string
	visit := func(n worktree.Node) error { seen = append(seen, n.Path.String()); return nil }

	if err := New().ClassifyRootFile(context.Background(), paths.New(root), scope, "bad", visit); err == nil || !strings.Contains(err.Error(), `"bad"`) {
		t.Errorf("ClassifyRootFile(bad) = %v, want the native-name refusal", err)
	}
	writeEntry(t, root, ".awaignore", "bad\n")
	if err := New().ClassifyRootFile(context.Background(), paths.New(root), scope, "bad", visit); err != nil {
		t.Errorf("ClassifyRootFile(excluded bad) = %v, want no check and no node", err)
	}
	if len(seen) != 0 {
		t.Errorf("recorded %v under a refused or excluded name", seen)
	}
}
