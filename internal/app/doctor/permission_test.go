package doctor

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	dom "awarer/internal/domain/doctor"
)

// runWithPermissions runs doctor with a chosen permission-check method, so both
// platforms' projections are exercised on whichever host runs the suite.
func runWithPermissions(t *testing.T, e *env, p dom.PermissionCheck, req Request) dom.DoctorResult {
	t.Helper()
	req.Project = e.project
	if len(req.Resolved.Config().Scope.Include) == 0 {
		req.Resolved = resolvedConfig(e.cfg)
	}
	s := New(noGit())
	s.permissions = p
	res, err := s.Run(context.Background(), req)
	if err != nil {
		t.Fatalf("doctor: %v", err)
	}
	return res
}

func TestEveryReportNamesThePlatformPermissionCheck(t *testing.T) {
	want := dom.PermissionPOSIXModeBits
	if runtime.GOOS == "windows" {
		want = dom.PermissionWindowsACLUnassessed
	}
	e := newEnv(t)
	for name, req := range map[string]Request{"ordinary": {}, "strict": {Strict: true}, "repair": {Repair: true}} {
		if got := e.run(t, noGit(), req).PermissionCheck(); got != want {
			t.Errorf("%s report permission check = %q, want %q", name, got, want)
		}
	}
}

func TestUnassessedPermissionsNeitherPassNorFind(t *testing.T) {
	e := newEnv(t)
	e.checkpointWith(t, e.cfg, map[string]string{"calc.go": "package calc"})
	if runtime.GOOS != "windows" {
		// A mode the Unix check would flag: unassessed must not report it, and must
		// not count the skipped inspection as a pass either.
		layout, _ := e.project.Paths()
		if err := os.Chmod(layout.TmpDir(), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	res := runWithPermissions(t, e, dom.PermissionWindowsACLUnassessed, Request{})
	if res.Health() != dom.HealthOK || res.NeedsAttention() || len(res.Findings()) != 0 {
		t.Fatalf("unassessed permissions changed the verdict: health=%v findings=%+v", res.Health(), res.Findings())
	}
	if runtime.GOOS == "windows" {
		return
	}
	layout, _ := e.project.Paths()
	if err := os.Chmod(layout.TmpDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	assessed := runWithPermissions(t, e, dom.PermissionPOSIXModeBits, Request{})
	unassessed := runWithPermissions(t, e, dom.PermissionWindowsACLUnassessed, Request{})
	if got, want := unassessed.Summary().Passed, assessed.Summary().Passed-1; got != want {
		t.Fatalf("unassessed passed = %d, want %d: the omitted check must not count as a pass", got, want)
	}
}

func TestUnassessedPermissionsKeepIndependentFindings(t *testing.T) {
	e := newEnv(t)
	layout, _ := e.project.Paths()
	orphan := filepath.Join(layout.TmpDir(), ".orphan-123")
	if err := os.WriteFile(orphan, []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(orphan, old, old); err != nil {
		t.Fatal(err)
	}
	res := runWithPermissions(t, e, dom.PermissionWindowsACLUnassessed, Request{})
	if got := findingsByCode(res, dom.CodeOrphanTemp); len(got) != 1 || len(res.Findings()) != 1 {
		t.Fatalf("want exactly the orphan-temp finding, got %+v", res.Findings())
	}
	if s := res.Summary(); !res.NeedsAttention() || res.Health() != dom.HealthFailed || s.Warnings != 1 || s.Repairable != 1 {
		t.Fatalf("an independent repairable finding lost its consequences: health=%v summary=%+v", res.Health(), s)
	}
}
