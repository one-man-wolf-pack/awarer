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
// could not release that lock. An operator's interrupt stays exit 130 and the wait
// running out stays exit 6; either way the diagnostic names the lock left behind
// rather than implying it was released.
func TestCollectorWaitGivenUpWithItsLockStillHeld(t *testing.T) {
	errUnreleased := errors.New(`lockfile: releasing lock "gc.lock": permission denied`)
	for _, tc := range []struct {
		name      string
		interrupt bool
		want      ExitCode
		wantMsg   string
	}{
		{"interrupted", true, ExitInterrupted, "interrupted"},
		{"timed out", false, ExitLockTimeout, "timed out waiting for an active writer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := initProject(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			prev := acquireCollectorExclusive
			acquireCollectorExclusive = func(context.Context, string, string, lockfile.Operation, lockfile.Owner) (*lockfile.Lease, error) {
				if tc.interrupt {
					cancel()
				}
				return nil, &lockfile.AbandonError{
					Err:     fmt.Errorf("lockfile: doctor-repair timed out waiting for an active writer to finish (run): %w", lockfile.ErrLockTimeout),
					Release: errUnreleased,
				}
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
