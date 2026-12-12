package lockfile

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// acquisitionClass is one of the bounded waits callers drive: a writer standing down
// for a collector, an exclusive lock held by another holder, and a collector waiting
// for an in-flight writer. hold takes the protection that makes acquire wait and
// returns its release; acquire is the attempt under test. waitsOn names the exclusive
// lock the wait is blocked by, when there is one: its end must say which lock it was.
type acquisitionClass struct {
	name    string
	waitsOn string
	hold    func(t *testing.T, root, locks string) func()
	acquire func(ctx context.Context, root, locks string, owner Owner) (*Lease, error)
}

func holdExclusive(name string) func(t *testing.T, root, locks string) func() {
	return func(t *testing.T, root, locks string) func() {
		t.Helper()
		l, err := AcquireExclusive(context.Background(), root, locks, name, OpGC, Owner{})
		if err != nil {
			t.Fatalf("holding %s: %v", name, err)
		}
		return func() { _ = l.Release() }
	}
}

func holdWriter(t *testing.T, root, locks string) func() {
	t.Helper()
	l, err := AcquirePresence(context.Background(), root, locks, OpCheckpoint, Owner{})
	if err != nil {
		t.Fatalf("holding a writer presence: %v", err)
	}
	return func() { _ = l.Release() }
}

func acquisitionClasses() []acquisitionClass {
	return []acquisitionClass{
		{
			name:    "presence behind an active collector",
			waitsOn: CollectorLockName,
			hold:    holdExclusive(CollectorLockName),
			acquire: func(ctx context.Context, root, locks string, o Owner) (*Lease, error) {
				return AcquirePresence(ctx, root, locks, OpCheckpoint, o)
			},
		},
		{
			name:    "collector lock held by another collector",
			waitsOn: CollectorLockName,
			hold:    holdExclusive(CollectorLockName),
			acquire: func(ctx context.Context, root, locks string, o Owner) (*Lease, error) {
				return AcquireExclusive(ctx, root, locks, CollectorLockName, OpGC, o)
			},
		},
		{
			name:    "restore lock held by another restore",
			waitsOn: RestoreLockName,
			hold:    holdExclusive(RestoreLockName),
			acquire: func(ctx context.Context, root, locks string, o Owner) (*Lease, error) {
				return AcquireExclusive(ctx, root, locks, RestoreLockName, OpRestore, o)
			},
		},
		{
			name: "collector draining an in-flight writer",
			hold: holdWriter,
			acquire: func(ctx context.Context, root, locks string, o Owner) (*Lease, error) {
				return AcquireCollectorExclusive(ctx, root, locks, OpDoctorRepair, o)
			},
		},
	}
}

// TestLockWaitEndIsTimeoutOnlyWhenItsDeadlineExpires drives every bounded wait under
// protection that is actually held. The wait's own deadline running out — including
// the zero timeout's already-expired one — is ErrLockTimeout; the operation's root
// context being cancelled is that cancellation and never a timeout, even with most of
// the configured wait still to go.
func TestLockWaitEndIsTimeoutOnlyWhenItsDeadlineExpires(t *testing.T) {
	cancelled := func() (context.Context, context.CancelFunc) {
		root, cancel := context.WithCancel(context.Background())
		cancel()
		return context.WithTimeout(root, time.Hour)
	}
	ends := []struct {
		name        string
		ctx         func() (context.Context, context.CancelFunc)
		wantTimeout bool
	}{
		{"root cancelled", cancelled, false},
		{"configured wait expired", func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), 30*time.Millisecond)
		}, true},
		{"zero timeout", func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), 0)
		}, true},
	}
	for _, class := range acquisitionClasses() {
		for _, end := range ends {
			t.Run(class.name+"/"+end.name, func(t *testing.T) {
				root := t.TempDir()
				locks := filepath.Join(root, ".awa", "locks")
				release := class.hold(t, root, locks)
				defer release()

				ctx, cancel := end.ctx()
				defer cancel()
				lease, err := class.acquire(ctx, root, locks, Owner{})
				if err == nil {
					_ = lease.Release()
					t.Fatal("acquired protection another holder still holds")
				}
				timedOut, interrupted := errors.Is(err, ErrLockTimeout), errors.Is(err, context.Canceled)
				if end.wantTimeout && (!timedOut || interrupted) {
					t.Fatalf("err = %v, want ErrLockTimeout and no cancellation", err)
				}
				if !end.wantTimeout && (!interrupted || timedOut) {
					t.Fatalf("err = %v, want context.Canceled and no ErrLockTimeout", err)
				}
				if class.waitsOn != "" {
					if !strings.Contains(err.Error(), class.waitsOn) {
						t.Fatalf("err = %v, want it to name the lock it waited for (%s)", err, class.waitsOn)
					}
					if _, err := os.Lstat(filepath.Join(locks, class.waitsOn)); err != nil {
						t.Fatalf("the ended wait removed the held %s: %v", class.waitsOn, err)
					}
				}
			})
		}
	}
}

// TestLockWaitCancelledMidWaitIsAnInterruption cancels the root context only once a
// collector has polled the in-flight writer more than once — inside the wait, not
// before it — and still gets the cancellation, with the collector lock it took while
// waiting released again.
func TestLockWaitCancelledMidWaitIsAnInterruption(t *testing.T) {
	root := t.TempDir()
	locks := filepath.Join(root, ".awa", "locks")
	defer holdWriter(t, root, locks)()

	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx, stop := context.WithTimeout(parent, time.Hour)
	defer stop()
	polls := 0
	owner := Owner{Now: func() time.Time {
		// The writer check reads the clock once per poll; the third read is the second
		// poll of a wait already in progress.
		if polls++; polls == 3 {
			cancel()
		}
		return time.Now()
	}}
	lease, err := AcquireCollectorExclusive(ctx, root, locks, OpDoctorRepair, owner)
	if err == nil {
		_ = lease.Release()
		t.Fatal("acquired exclusive access while a writer was active")
	}
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrLockTimeout) {
		t.Fatalf("err = %v, want context.Canceled and no ErrLockTimeout", err)
	}
	var abandoned *AbandonError
	if errors.As(err, &abandoned) {
		t.Fatalf("the abandoned collector lock was not released: %v", abandoned.Release)
	}
	if polls < 3 {
		t.Fatalf("the cancellation landed after %d clock reads, not inside the wait", polls)
	}
	again, err := AcquireExclusive(context.Background(), root, locks, CollectorLockName, OpGC, Owner{})
	if err != nil {
		t.Fatalf("collector lock still held after the interrupted wait: %v", err)
	}
	_ = again.Release()
}

// TestZeroTimeoutStillAcquiresFreeProtection: a zero wait fails fast only on held
// protection; a live operation still takes a free lock of every class.
func TestZeroTimeoutStillAcquiresFreeProtection(t *testing.T) {
	for _, class := range acquisitionClasses() {
		t.Run(class.name, func(t *testing.T) {
			root := t.TempDir()
			locks := filepath.Join(root, ".awa", "locks")
			ctx, cancel := context.WithTimeout(context.Background(), 0)
			defer cancel()
			lease, err := class.acquire(ctx, root, locks, Owner{})
			if err != nil {
				t.Fatalf("zero-timeout acquisition of free protection: %v", err)
			}
			if err := lease.Release(); err != nil {
				t.Fatalf("release: %v", err)
			}
		})
	}
}
