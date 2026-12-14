package runstore_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"awarer/internal/domain/runcache"
	"awarer/internal/domain/worktree"
	"awarer/internal/infra/runstore"
)

// The generation-2 run store the published v0.4.1 release wrote; see PROVENANCE.md
// beside it. The acceptance suite reads the same bytes through the compiled binary.
const predecessorV2Runs = "../../../test/acceptance/testdata/predecessor-v2/records/runs"

const (
	v2ReusableRun = "18f120a8e2e55b18fd32b88503e46e2c"
	v2MutatingRun = "18f120a8e81577305531befa335c22ca"
)

// predecessorV2Store copies the retained records unchanged into a fresh store.
func predecessorV2Store(t *testing.T) *runstore.Repo {
	t.Helper()
	r, layout, _ := newStore(t)
	err := filepath.WalkDir(predecessorV2Runs, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(predecessorV2Runs, p)
		if err != nil {
			return err
		}
		dst := filepath.Join(layout.RunsDir(), rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		data, err := os.ReadFile(p) //nolint:gosec // test fixture path
		if err != nil {
			return err
		}
		return os.WriteFile(dst, data, 0o444)
	})
	if err != nil {
		t.Fatalf("installing the predecessor fixture: %v", err)
	}
	return r
}

func v2Get(t *testing.T, r *runstore.Repo, id string) runcache.RunEntry {
	t.Helper()
	rid, err := runcache.ParseRunID(id)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := r.Get(rid)
	if err != nil {
		t.Fatalf("the v0.4.1 run %s is unreadable: %v", id, err)
	}
	return entry
}

func readAllFrom(t *testing.T, open func() (io.ReadCloser, error)) string {
	t.Helper()
	rc, err := open()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rc.Close() }()
	data, err := io.ReadAll(rc)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func observedPaths(t *testing.T, read runcache.RunObservationRead) []string {
	t.Helper()
	cur, err := read.Manifest().Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cur.Close() }()
	var out []string
	for cur.Next() {
		out = append(out, cur.Record().Path().String())
	}
	if err := cur.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func frontierPaths(t *testing.T, c worktree.Coverage) []string {
	t.Helper()
	if c.Kind() != worktree.CoverageRecorded {
		t.Fatalf("coverage = %v, want the recorded coverage the producer wrote", c.Kind())
	}
	stream, _, ok := c.Frontier()
	if !ok {
		t.Fatal("recorded coverage carries no frontier")
	}
	cur, err := stream.Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cur.Close() }()
	var out []string
	for cur.Next() {
		out = append(out, cur.Record().Path.String())
	}
	if err := cur.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestPublishedGeneration2RunsReadThroughCurrentPaths reads records v0.4.1 wrote
// through the current entry, payload, observation and key-pointer paths. Get also
// recomputes each recorded key from its recorded inputs, so it fails if the current
// key encoding no longer reproduces the predecessor's keys.
func TestPublishedGeneration2RunsReadThroughCurrentPaths(t *testing.T) {
	r := predecessorV2Store(t)

	reusable := v2Get(t, r, v2ReusableRun)
	if got := reusable.KeyInput.AwaVersion; got != "v0.4.1" {
		t.Errorf("recorded awa version = %q, want v0.4.1", got)
	}
	if reusable.Exit.Kind != runcache.ExitNormal || reusable.Exit.Code != 0 {
		t.Errorf("exit = %+v, want normal 0", reusable.Exit)
	}
	if !reusable.Reuse.IsReusable() || !reusable.Decision.Cacheable {
		t.Errorf("reuse = %s decision = %+v, want the recorded reusable publication", reusable.Reuse, reusable.Decision)
	}
	if got := readAllFrom(t, func() (io.ReadCloser, error) { return r.OpenStdout(reusable.ID) }); got != "fixture stdout\n" {
		t.Errorf("stdout = %q", got)
	}
	if got := readAllFrom(t, func() (io.ReadCloser, error) { return r.OpenStderr(reusable.ID) }); got != "fixture stderr\n" {
		t.Errorf("stderr = %q", got)
	}

	// The pointer still resolves the stored key. That is preserved history, not a
	// claim that a current invocation keys the same way.
	hit, ok, err := r.Lookup(reusable.Key)
	if err != nil || !ok || hit.Entry().ID != reusable.ID {
		t.Fatalf("the predecessor key pointer = ok %v err %v, want run %s", ok, err, v2ReusableRun)
	}

	mutating := v2Get(t, r, v2MutatingRun)
	if mutating.Reuse.IsReusable() || mutating.Reuse.Reason().String() != "mutated-state" {
		t.Errorf("mutating run reuse = %s (%s), want non-reusable mutated-state", mutating.Reuse, mutating.Reuse.Reason())
	}
	if _, ok, err := r.Lookup(mutating.Key); ok || err != nil {
		t.Errorf("a non-reusable predecessor run resolves through a pointer: ok %v err %v", ok, err)
	}

	for _, c := range []struct {
		entry runcache.RunEntry
		after bool
		paths []string
	}{
		{reusable, false, []string{".awaignore", "input.txt"}},
		{reusable, true, []string{".awaignore", "input.txt"}},
		{mutating, false, []string{".awaignore", "input.txt"}},
		{mutating, true, []string{".awaignore", "input.txt", "made.txt"}},
	} {
		read, err := r.Observation(c.entry.ID, c.after)
		if err != nil {
			t.Fatalf("observation %s after=%v: %v", c.entry.ID.Short(), c.after, err)
		}
		recorded := c.entry.Before
		if c.after {
			recorded = c.entry.After
		}
		if read.TreeHash() != recorded.Manifest.TreeHash || recorded.Manifest.RecordCount != len(c.paths) {
			t.Errorf("observation %s after=%v tree %s, recorded %s with %d records (want %d)", c.entry.ID.Short(), c.after,
				read.TreeHash(), recorded.Manifest.TreeHash, recorded.Manifest.RecordCount, len(c.paths))
		}
		if got := observedPaths(t, read); !slices.Equal(got, c.paths) {
			t.Errorf("observation %s after=%v paths = %v, want %v", c.entry.ID.Short(), c.after, got, c.paths)
		}
		if got := frontierPaths(t, read.Coverage()); !slices.Equal(got, []string{".awa", "excluded"}) {
			t.Errorf("observation %s after=%v frontier = %v, want the .awa and excluded boundaries", c.entry.ID.Short(), c.after, got)
		}
	}
	if mutating.Before.Manifest.TreeHash == mutating.After.Manifest.TreeHash {
		t.Error("the mutating run's observations share one tree hash")
	}
}
