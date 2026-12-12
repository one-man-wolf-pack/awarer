package gc

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	gcdom "awarer/internal/domain/gc"
	"awarer/internal/domain/paths"
	"awarer/internal/infra/lockfile"
)

// TestLockStagingIsClassifiedByTheExistingTempRules: a staged lock token left behind
// by a crashed publisher is reclaimed through the ordinary age-based temp
// classification, a fresh one is retained as possibly in progress, and neither blocks
// the plan as a lock.
func TestLockStagingIsClassifiedByTheExistingTempRules(t *testing.T) {
	now := time.Now()
	e := newEnv(t)
	stage := lockfile.StagingDir(paths.New(e.root).LocksDir())
	if err := os.MkdirAll(stage, paths.DirPerm); err != nil {
		t.Fatal(err)
	}
	fresh := filepath.Join(stage, ".tmp-1-1")
	stale := filepath.Join(stage, ".tmp-2-2")
	for _, p := range []string{fresh, stale} {
		if err := os.WriteFile(p, []byte(`{"schema_vers`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := now.Add(-90 * 24 * time.Hour)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}

	pl := e.plan(t, now, fakeGit{}, mustRequest(t, true, gcdom.FilterAll, gcdom.KeepLastDefault, 0, false))
	if pl.Blocked() {
		t.Fatalf("lock staging blocked the plan: %+v", pl.Candidates())
	}
	want := map[string]gcdom.RetentionReason{fresh: gcdom.ReasonTempFresh, stale: gcdom.ReasonTempStale}
	for _, c := range pl.Candidates() {
		if c.Kind() == gcdom.KindLock {
			t.Errorf("lock candidate from staging: %+v", c)
		}
		if reason, ok := want[c.Path()]; ok {
			if c.Kind() != gcdom.KindTemp || c.Reason() != reason {
				t.Errorf("%s = %s/%s, want temp/%s", c.Path(), c.Kind(), c.Reason(), reason)
			}
			delete(want, c.Path())
		}
	}
	if len(want) != 0 {
		t.Errorf("staged files not classified as temp: %v", want)
	}
}
