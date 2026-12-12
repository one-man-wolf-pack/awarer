package doctor

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	dom "awarer/internal/domain/doctor"
	"awarer/internal/infra/lockfile"
)

// TestLockStagingFollowsTheTempLifecycle: a file left in the lock token staging
// directory is temp state under the existing age rule, never a lock. A fresh one may
// belong to a publication in progress and is a non-repairable warning; an old one is
// an orphan that --repair removes. Neither is reported as a lock, and the staging
// directory itself is never one.
func TestLockStagingFollowsTheTempLifecycle(t *testing.T) {
	e := newEnv(t)
	layout, _ := e.project.Paths()
	stage := lockfile.StagingDir(layout.LocksDir())
	if err := os.MkdirAll(stage, 0o700); err != nil {
		t.Fatal(err)
	}
	fresh := filepath.Join(stage, ".tmp-1-1")
	orphan := filepath.Join(stage, ".tmp-2-2")
	for _, p := range []string{fresh, orphan} {
		if err := os.WriteFile(p, []byte(`{"schema_vers`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(orphan, old, old); err != nil {
		t.Fatal(err)
	}

	res := e.run(t, noGit(), Request{})
	assertNoLockFindings(t, res)
	got := findingsByCode(res, dom.CodeOrphanTemp)
	if len(got) != 2 {
		t.Fatalf("want two temp findings for the staged files, got %+v", res.Findings())
	}
	for _, f := range got {
		if want := f.Path() == orphan; f.Repairable() != want {
			t.Fatalf("%s repairable = %v, want %v", f.Path(), f.Repairable(), want)
		}
	}

	res = e.run(t, noGit(), Request{Repair: true})
	assertNoLockFindings(t, res)
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatalf("orphan staged file still present after repair: %v", err)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatalf("repair removed a fresh staged file: %v", err)
	}
}

func assertNoLockFindings(t *testing.T, res dom.DoctorResult) {
	t.Helper()
	for _, code := range []dom.FindingCode{dom.CodeLockStale, dom.CodeLockUnknown} {
		if got := findingsByCode(res, code); len(got) != 0 {
			t.Fatalf("staging reported as a lock: %+v", got)
		}
	}
}
