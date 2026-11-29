package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"awarer/internal/infra/lockfile"
)

// TestCollectorWaitGivenUpWithItsLockStillHeld drives doctor --repair through an
// acquisition that took the collector lock, gave up waiting for writers and then
// could not release that lock. The reason it gave up is the lock library's, as the
// real acquisition states it: an interruption stays exit 130 and the wait running out
// stays exit 6; either way the diagnostic names the lock left behind rather than
// implying it was released. A failed check while the root context happens to be
// cancelled keeps its own exit rather than being renamed an interruption.
func TestCollectorWaitGivenUpWithItsLockStillHeld(t *testing.T) {
	errUnreleased := errors.New(`lockfile: releasing lock "gc.lock": permission denied`)
	const blocked = "lockfile: doctor-repair waiting for an active writer to finish (run)"
	for _, tc := range []struct {
		name    string
		cancel  bool
		gaveUp  error
		want    ExitCode
		wantMsg string
	}{
		{"interrupted", true, fmt.Errorf("%s; the wait was interrupted: %w", blocked, context.Canceled), ExitInterrupted, "interrupted"},
		{"timed out", false, fmt.Errorf("%s: %w", blocked, lockfile.ErrLockTimeout), ExitLockTimeout, blocked},
		{"unknown lock while cancelled", true, fmt.Errorf("lockfile: doctor-repair cannot proceed: %w", lockfile.ErrLockUnknown), ExitGenericError, "conflicting lock is unrecognized"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := initProject(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			prev := acquireCollectorExclusive
			acquireCollectorExclusive = func(context.Context, string, string, lockfile.Operation, lockfile.Owner) (*lockfile.Lease, error) {
				if tc.cancel {
					cancel()
				}
				return nil, &lockfile.AbandonError{Err: tc.gaveUp, Release: errUnreleased}
			}
			t.Cleanup(func() { acquireCollectorExclusive = prev })

			var out, errBuf bytes.Buffer
			code := Run(ctx, []string{"doctor", "--repair", "--root", root}, &out, &errBuf)
			stderr := errBuf.String()
			if code != int(tc.want) {
				t.Fatalf("exit = %d, want %d\nstderr: %s", code, tc.want, stderr)
			}
			for _, want := range []string{tc.wantMsg, "releasing a lock this command held failed", errUnreleased.Error(), "awa doctor reports a lock left behind"} {
				if !strings.Contains(stderr, want) {
					t.Errorf("stderr missing %q:\n%s", want, stderr)
				}
			}
		})
	}
}
