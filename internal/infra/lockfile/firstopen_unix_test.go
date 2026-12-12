//go:build darwin || linux || freebsd

package lockfile

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// TestConcurrentFirstOpenOfExclusiveLock is the D1 witness on the native opening path.
// Round after round, several openers race to open a not-yet-existing gc.lock or
// restore.lock in a stable, already-open locks directory. On macOS a descriptor-
// relative O_CREAT that loses the creation race to another opener has been observed to
// fail with ENOENT although the name then exists. Every opener must get a descriptor,
// and all of them the one inode the winner created: losing the race opens the
// established file and never creates or replaces another.
func TestConcurrentFirstOpenOfExclusiveLock(t *testing.T) {
	const rounds, openers = 300, 8
	for _, name := range []string{CollectorLockName, RestoreLockName} {
		t.Run(name, func(t *testing.T) {
			for r := 0; r < rounds; r++ {
				locks := t.TempDir()
				dir, err := os.Open(locks)
				if err != nil {
					t.Fatal(err)
				}
				inodes := make([]uint64, openers)
				errs := make([]error, openers)
				start := make(chan struct{})
				var wg sync.WaitGroup
				for i := 0; i < openers; i++ {
					wg.Add(1)
					go func(i int) {
						defer wg.Done()
						<-start
						f, err := openExclusiveFile(dir, name)
						if err != nil {
							errs[i] = err
							return
						}
						defer func() { _ = f.Close() }()
						var st unix.Stat_t
						if err := unix.Fstat(int(f.Fd()), &st); err != nil {
							errs[i] = err
							return
						}
						inodes[i] = st.Ino
					}(i)
				}
				close(start)
				wg.Wait()
				_ = dir.Close()
				for i, err := range errs {
					if err != nil {
						t.Fatalf("round %d opener %d: %v", r, i, err)
					}
					if inodes[i] != inodes[0] {
						t.Fatalf("round %d: openers got different files (%d, %d)", r, inodes[0], inodes[i])
					}
				}
			}
		})
	}
}

// TestExclusiveLockOpeningKeepsItsRefusals: the race handling opens only an
// established regular file. A symbolic link in the lock's place is refused, not
// followed; a leftover the user cannot write is still opened read-only for flock;
// and an absent lock in a directory the user cannot write fails instead of being
// treated as acquired.
func TestExclusiveLockOpeningKeepsItsRefusals(t *testing.T) {
	t.Run("symlink", func(t *testing.T) {
		root := t.TempDir()
		locks := locksDirFor(root)
		if err := os.MkdirAll(locks, 0o700); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(t.TempDir(), "elsewhere")
		if err := os.WriteFile(target, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(locks, CollectorLockName)); err != nil {
			t.Fatal(err)
		}
		_, err := AcquireExclusive(context.Background(), root, locks, CollectorLockName, OpGC, Owner{})
		if err == nil || !errors.Is(err, syscall.ELOOP) {
			t.Fatalf("AcquireExclusive through a symlink: %v, want ELOOP", err)
		}
		if raw, _ := os.ReadFile(target); len(raw) != 0 {
			t.Fatalf("the link target was written: %q", raw)
		}
	})
	t.Run("read-only leftover", func(t *testing.T) {
		root := t.TempDir()
		locks := locksDirFor(root)
		if err := os.MkdirAll(locks, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(locks, RestoreLockName), []byte("{}"), 0o444); err != nil {
			t.Fatal(err)
		}
		lease, err := AcquireExclusive(context.Background(), root, locks, RestoreLockName, OpRestore, Owner{})
		if err != nil {
			t.Fatalf("AcquireExclusive over a read-only leftover: %v", err)
		}
		if err := lease.Release(); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("unwritable directory", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root ignores directory permissions")
		}
		root := t.TempDir()
		locks := locksDirFor(root)
		if err := os.MkdirAll(locks, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(locks, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(locks, 0o700) })
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if _, err := AcquireExclusive(ctx, root, locks, CollectorLockName, OpGC, Owner{}); err == nil {
			t.Fatal("AcquireExclusive created nothing yet succeeded")
		}
	})
}
