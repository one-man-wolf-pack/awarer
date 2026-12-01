package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"awarer/internal/app/lockrelease"
	apprestore "awarer/internal/app/restore"
	apprun "awarer/internal/app/run"
	"awarer/internal/domain/checkpoint"
	domdoctor "awarer/internal/domain/doctor"
	domrestore "awarer/internal/domain/restore"
	"awarer/internal/domain/runcache"
	"awarer/internal/domain/worktree"
	"awarer/internal/infra/lockfile"
)

// TestReleaseOnlyFailureIsAGenericAwaFailure: with no failure of its own, an
// operation whose lock release failed exits 1 — never the lock-timeout or
// corruption exit the release's cause might suggest — and its message keeps the
// completed result and the release cause, so it is not read as a rollback.
func TestReleaseOnlyFailureIsAGenericAwaFailure(t *testing.T) {
	for _, cause := range []error{
		errors.New("unlink .awa/locks/presence-x: access is denied"),
		fmt.Errorf("withdrawing: %w", lockfile.ErrLockTimeout),
		fmt.Errorf("reading: %w", checkpoint.ErrCorruptStore),
	} {
		err := classifyWithRelease(lockrelease.Join(nil, cause), "checkpoint abc was published", classifyCheckpointError)
		var coded *codedError
		if !errors.As(err, &coded) || coded.Code() != ExitGenericError {
			t.Fatalf("release-only failure (%v) = %v, want exit 1", cause, err)
		}
		for _, want := range []string{"checkpoint abc was published", cause.Error(), "releasing a lock", "awa doctor"} {
			if !strings.Contains(coded.Error(), want) {
				t.Errorf("release-only message %q missing %q", coded.Error(), want)
			}
		}
	}
}

// TestPrimaryFailureKeepsItsClassificationWithTheReleaseFailure: the operation's
// own failure decides the exit; every release failure is reported beside it.
func TestPrimaryFailureKeepsItsClassificationWithTheReleaseFailure(t *testing.T) {
	first, second := errors.New("token busy"), errors.New("collector busy")
	cases := []struct {
		name    string
		primary error
		want    ExitCode
	}{
		{"lock timeout", fmt.Errorf("waiting: %w", lockfile.ErrLockTimeout), ExitLockTimeout},
		{"corruption", fmt.Errorf("reading: %w", checkpoint.ErrCorruptStore), ExitStateActionRequired},
		{"interrupt", fmt.Errorf("scanning: %w", context.Canceled), ExitInterrupted},
		{"generic", errors.New("disk full"), ExitGenericError},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := lockrelease.Join(lockrelease.Join(tc.primary, first), second)
			got := classifyWithRelease(err, "", classifyCheckpointError)
			var coded *codedError
			if !errors.As(got, &coded) || coded.Code() != tc.want {
				t.Fatalf("classified %v as %v, want exit %d", err, got, tc.want)
			}
			for _, want := range []string{"token busy", "collector busy"} {
				if !strings.Contains(coded.Error(), want) {
					t.Errorf("message %q missing release failure %q", coded.Error(), want)
				}
			}
		})
	}
	if got := classifyWithRelease(errors.New("disk full"), "", classifyCheckpointError); got.Error() != "disk full" {
		t.Errorf("without a release failure the classifier is unchanged, got %v", got)
	}
}

// TestRunReleaseFailureReportsTheChildOutcome: a run whose lock failed to release
// exits 1, not the child's code, and names the recorded run and the child's own
// exit, which the record keeps.
func TestRunReleaseFailureReportsTheChildOutcome(t *testing.T) {
	id, err := runcache.NewRunID(time.Now().UnixNano(), strings.NewReader("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	miss := apprun.Result{Status: runcache.CacheMiss, RunID: id, ExitCode: 3, Recorded: true}
	got := classifyWithRelease(lockrelease.Join(nil, errors.New("busy")), runCompleted(miss, false), classifyRunError)
	var coded *codedError
	if !errors.As(got, &coded) || coded.Code() != ExitGenericError {
		t.Fatalf("run release failure = %v, want exit 1", got)
	}
	for _, want := range []string{"exited 3", id.String(), "busy"} {
		if !strings.Contains(coded.Error(), want) {
			t.Errorf("message %q missing %q", coded.Error(), want)
		}
	}
	hit := apprun.Result{Status: runcache.CacheHit, RunID: id, ExitCode: 0, Recorded: true}
	if s := runCompleted(hit, false); !strings.Contains(s, "replayed") || !strings.Contains(s, id.String()) {
		t.Errorf("hit completion %q, want the replayed run", s)
	}
	unrecorded := apprun.Result{Status: runcache.CacheMiss, ExitCode: 2, Execution: apprun.Execution{StartedAt: time.Now()}}
	if s := runCompleted(unrecorded, false); !strings.Contains(s, "exited 2") || !strings.Contains(s, "nothing was recorded") {
		t.Errorf("unrecorded completion %q", s)
	}
	if s := runCompleted(apprun.Result{}, false); s != "" {
		t.Errorf("a run that never started reports %q, want nothing", s)
	}
}

// TestRestoreReleaseFailureKeepsTheAppliedChange: an applied restore whose locks
// failed to release names what it changed and the recovery observation; a partial
// or cancelled outcome keeps its own failure classification.
func TestRestoreReleaseFailureKeepsTheAppliedChange(t *testing.T) {
	src, err := domrestore.NewSource(domrestore.SourceCheckpoint, "gmqd3dbpvs42abcd", "gmqd3dbpvs42abcd", "latest")
	if err != nil {
		t.Fatal(err)
	}
	rel, err := worktree.ParseRelPath("src/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	sel, err := domrestore.NewPathSelection([]worktree.RelPath{rel})
	if err != nil {
		t.Fatal(err)
	}
	op, err := domrestore.NewOperationID(time.Now().UnixNano(), strings.NewReader("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	result := func(in domrestore.ResultInput) apprestore.Result {
		in.Source, in.Selection = src, sel
		r, err := domrestore.NewApplyResult(in)
		if err != nil {
			t.Fatal(err)
		}
		return apprestore.Result{Result: r, RecoveryRef: "restore:" + op.String() + ":before"}
	}
	released := lockrelease.Join(lockrelease.Join(nil, errors.New("presence busy")), errors.New("exclusive busy"))

	applied := result(domrestore.ResultInput{Outcome: domrestore.OutcomeApplied, Completed: 2, Recovery: op})
	got := classifyRestoreRelease(released, applied)
	var coded *codedError
	if !errors.As(got, &coded) || coded.Code() != ExitGenericError {
		t.Fatalf("applied restore with failed releases = %v, want exit 1", got)
	}
	for _, want := range []string{"applied 2 operation(s)", applied.RecoveryRef, "presence busy", "exclusive busy"} {
		if !strings.Contains(coded.Error(), want) {
			t.Errorf("message %q missing %q", coded.Error(), want)
		}
	}

	cancelled := result(domrestore.ResultInput{Outcome: domrestore.OutcomeCancelled, Remaining: 1})
	if !errors.As(classifyRestoreRelease(released, cancelled), &coded) || coded.Code() != ExitInterrupted {
		t.Errorf("cancelled restore with a failed release = %v, want the interrupt exit kept", coded)
	}
}

// TestDoctorStoppedPartWayReportsItsCompletedRepairs: a repair pass interrupted after
// completing a repair exits 130 whether or not its lock release also failed, and the
// message names the completed repair — and the release failure when there is one —
// instead of reading as a pass that did nothing.
func TestDoctorStoppedPartWayReportsItsCompletedRepairs(t *testing.T) {
	f, err := domdoctor.NewFinding(domdoctor.CodeIncompletePublication, domdoctor.SeverityWarning, domdoctor.SubsystemCheckpoints,
		"checkpoints/x", "x", "incomplete publication", true)
	if err != nil {
		t.Fatal(err)
	}
	repaired, err := f.MarkRepaired()
	if err != nil {
		t.Fatal(err)
	}
	res := domdoctor.NewResult(0, []domdoctor.Finding{repaired, f})
	interrupted := fmt.Errorf("removing remnant: %w", context.Canceled)
	for _, tc := range []struct {
		name string
		err  error
		want []string
	}{
		{"interrupted", interrupted, []string{"interrupted", "doctor --repair repaired 1 finding(s)"}},
		{"interrupted and unreleased", lockrelease.Join(interrupted, errors.New("collector token busy")),
			[]string{"interrupted", "doctor --repair repaired 1 finding(s)", "collector token busy", "awa doctor"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyWithRelease(tc.err, doctorCompleted(res), classifyDoctorError)
			var coded *codedError
			if !errors.As(got, &coded) || coded.Code() != ExitInterrupted {
				t.Fatalf("classified %v as %v, want exit 130", tc.err, got)
			}
			for _, want := range tc.want {
				if !strings.Contains(coded.Error(), want) {
					t.Errorf("message %q missing %q", coded.Error(), want)
				}
			}
		})
	}
}
