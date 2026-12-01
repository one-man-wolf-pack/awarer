package process

import (
	"errors"
	"testing"
	"time"

	"awarer/internal/domain/runcache"
)

// TestUnavailableOutcomeKeepsOnlyTheKnownStart: a process that started but whose wait
// established no process state is reported as ErrOutcomeUnavailable, keeping the
// wait's cause and the known start, and inventing no exit, finish time or duration.
func TestUnavailableOutcomeKeepsOnlyTheKnownStart(t *testing.T) {
	started := time.Unix(1_700_000_000, 0)
	cause := errors.New("wait: no child processes")
	res, err := waitResult(started, started.Add(time.Second), nil, cause)
	if !errors.Is(err, runcache.ErrOutcomeUnavailable) || !errors.Is(err, cause) {
		t.Fatalf("err = %v, want the unavailable outcome wrapping the wait's cause", err)
	}
	if errors.Is(err, runcache.ErrStartFailed) {
		t.Errorf("err = %v, an unavailable outcome is not a start failure", err)
	}
	if !res.StartedAt.Equal(started) {
		t.Errorf("StartedAt = %v, want the known start %v", res.StartedAt, started)
	}
	if !res.FinishedAt.IsZero() || res.Exit != (runcache.ExitStatus{}) {
		t.Errorf("result = %+v, want no finish time and no exit beyond the zero value", res)
	}
}
