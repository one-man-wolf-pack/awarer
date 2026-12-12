//go:build windows

package lockfile

import (
	"bufio"
	"context"
	"errors"
	"io"
	"math"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// fakeProcess scripts the native calls processAliveVia makes and records handles.
type fakeProcess struct {
	openErr    error
	terminated bool
	waitErr    error
	opened     int
	closed     int
	openPIDs   []uint32
}

func (f *fakeProcess) open(pid uint32) (windows.Handle, error) {
	f.openPIDs = append(f.openPIDs, pid)
	if f.openErr != nil {
		return 0, f.openErr
	}
	f.opened++
	return windows.Handle(100 + f.opened), nil
}

func (f *fakeProcess) signaled(windows.Handle) (bool, error) { return f.terminated, f.waitErr }

func (f *fakeProcess) close(windows.Handle) error {
	f.closed++
	return nil
}

// TestProcessAliveOutcomes decides each native outcome without privileges. Only a pid
// the system rejects as nonexistent, or a signaled (terminated) process object, proves
// the owner gone; a denial, any other open or wait failure, and a running process —
// which a reused pid looks exactly like — keep the lock protected. Every opened handle
// is closed.
func TestProcessAliveOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name string
		f    fakeProcess
		want bool
	}{
		{"no such process", fakeProcess{openErr: windows.ERROR_INVALID_PARAMETER}, false},
		{"access denied", fakeProcess{openErr: windows.ERROR_ACCESS_DENIED}, true},
		{"other open failure", fakeProcess{openErr: windows.ERROR_NOT_ENOUGH_MEMORY}, true},
		{"wait failed", fakeProcess{waitErr: windows.ERROR_ACCESS_DENIED}, true},
		{"running, or a reused pid", fakeProcess{}, true},
		{"terminated", fakeProcess{terminated: true}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := tc.f
			if got := processAliveVia(4242, f.open, f.signaled, f.close); got != tc.want {
				t.Fatalf("alive = %v, want %v", got, tc.want)
			}
			if f.closed != f.opened {
				t.Fatalf("opened %d handles, closed %d", f.opened, f.closed)
			}
		})
	}
}

// TestProcessAliveUnqueryablePID: a non-positive pid has no owner, and a pid outside
// the Windows range is never queried and proves nothing.
func TestProcessAliveUnqueryablePID(t *testing.T) {
	f := &fakeProcess{openErr: windows.ERROR_INVALID_PARAMETER}
	if processAliveVia(0, f.open, f.signaled, f.close) {
		t.Fatal("pid 0 reported alive")
	}
	if math.MaxInt > math.MaxUint32 && !processAliveVia(math.MaxUint32+1, f.open, f.signaled, f.close) {
		t.Fatal("an out-of-range pid lost its protection")
	}
	if len(f.openPIDs) != 0 {
		t.Fatalf("queried unqueryable pids: %v", f.openPIDs)
	}
}

// TestReusedPIDKeepsTheLockProtected: liveness evidence that cannot exclude pid reuse
// (a running process now holds the recorded pid) gives no reclamation authority, and
// neither does the record's age on its own host. A same-host collector token is waited
// on to the deadline, never reclaimed, and still blocks a writer.
func TestReusedPIDKeepsTheLockProtected(t *testing.T) {
	root := t.TempDir()
	locks := locksDirFor(root)
	now := time.Date(2026, 6, 24, 12, 0, 0, 0, time.UTC)
	reused := &fakeProcess{}
	alive := func(pid int) bool { return processAliveVia(pid, reused.open, reused.signaled, reused.close) }
	writeLockFixture(t, locks, Record{Operation: string(OpGC), PID: 3952, Hostname: "host", CreatedAt: now.Add(-48 * time.Hour)})

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if _, err := AcquireExclusive(ctx, root, locks, CollectorLockName, OpGC, fixedOwner("host", 5000, now, alive)); !errors.Is(err, ErrLockTimeout) {
		t.Fatalf("AcquireExclusive err = %v, want a timeout behind the protected token", err)
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel2()
	if _, err := AcquirePresence(ctx2, root, locks, OpCheckpoint, fixedOwner("host", 4321, now, alive)); !errors.Is(err, ErrLockTimeout) {
		t.Fatalf("AcquirePresence err = %v, want a timeout behind the protected collector", err)
	}
	raw, err := os.ReadFile(locks + `\gc.lock`)
	if err != nil || !strings.Contains(string(raw), `"pid": 3952`) {
		t.Fatalf("protected token changed: %q, %v", raw, err)
	}
}

// ownerHelperEnv selects TestLockOwnerHelper's role in a child process.
const ownerHelperEnv = "AWA_LOCKFILE_OWNER_HELPER"

// TestLockOwnerHelper is not a test: in a child started by startLockOwner it acquires
// the requested lock in the named root, reports readiness, and holds it until killed.
func TestLockOwnerHelper(t *testing.T) {
	role := os.Getenv(ownerHelperEnv)
	if role == "" {
		t.Skip("helper process only")
	}
	root := os.Getenv(ownerHelperEnv + "_ROOT")
	var err error
	switch role {
	case "writer":
		_, err = AcquirePresence(context.Background(), root, locksDirFor(root), OpRun, Owner{})
	case "collector":
		_, err = AcquireExclusive(context.Background(), root, locksDirFor(root), CollectorLockName, OpDoctorRepair, Owner{})
	case "exit259":
		// Report readiness, then terminate with the code that also spells STILL_ACTIVE
		// once the parent closes stdin.
		os.Stdout.WriteString("ready\n")
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(stillActiveCode)
	}
	if err != nil {
		os.Stdout.WriteString("error: " + err.Error() + "\n")
		os.Exit(2)
	}
	os.Stdout.WriteString("ready\n")
	time.Sleep(10 * time.Minute)
	os.Exit(0)
}

// stillActiveCode is the exit code GetExitCodeProcess also reports for a process that
// has not terminated (STILL_ACTIVE).
const stillActiveCode = 259

// startLockOwner starts a real child process that takes role's lock in root and
// returns once it holds it.
func startLockOwner(t *testing.T, root, role string) *exec.Cmd {
	t.Helper()
	cmd, _ := startHelper(t, root, role)
	return cmd
}

// startHelper starts TestLockOwnerHelper in role and returns once it reports ready,
// with the child's stdin for roles that wait on it.
func startHelper(t *testing.T, root, role string) (*exec.Cmd, io.WriteCloser) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestLockOwnerHelper$")
	cmd.Env = append(os.Environ(), ownerHelperEnv+"="+role, ownerHelperEnv+"_ROOT="+root)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "ready" {
		t.Fatalf("lock owner %s did not become ready: %q, %v", role, line, err)
	}
	return cmd, in
}

// killOwner terminates the owner and waits for that exact process to be gone.
func killOwner(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("killing owner: %v", err)
	}
	_ = cmd.Wait()
}

// TestProcessAliveRealChild: the native probe reports a real running child alive,
// and the same pid gone once the child has been terminated and waited for. This
// process is alive to itself.
func TestProcessAliveRealChild(t *testing.T) {
	if !ProcessAlive(os.Getpid()) {
		t.Fatal("this process reported dead")
	}
	cmd := startLockOwner(t, t.TempDir(), "idle")
	pid := cmd.Process.Pid
	if !ProcessAlive(pid) {
		t.Fatalf("running child %d reported dead", pid)
	}
	killOwner(t, cmd)
	if ProcessAlive(pid) {
		t.Fatalf("terminated child %d reported alive", pid)
	}
}

// TestTerminatedWithStillActiveCodeIsGone distinguishes termination from the exit-code
// sentinel. A real child exits with 259, the value GetExitCodeProcess also reports for
// a running process, while this test keeps its own handle open so the process object —
// and with it the pid — stays resolvable after the exit. A check that read the exit
// code would call that owner alive forever; the process object is signaled, so the
// owner is gone.
func TestTerminatedWithStillActiveCodeIsGone(t *testing.T) {
	cmd, in := startHelper(t, t.TempDir(), "exit259")
	pid := cmd.Process.Pid
	h, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		t.Fatalf("retaining a handle to the child: %v", err)
	}
	defer func() { _ = windows.CloseHandle(h) }()
	if !ProcessAlive(pid) {
		t.Fatalf("running child %d reported dead", pid)
	}

	_ = in.Close()
	if event, err := windows.WaitForSingleObject(h, 60_000); err != nil || event != windows.WAIT_OBJECT_0 {
		t.Fatalf("waiting for the child to exit: %d, %v", event, err)
	}
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil || code != stillActiveCode {
		t.Fatalf("child exit code = %d, %v; want %d, the ambiguous sentinel", code, err, stillActiveCode)
	}
	if ProcessAlive(pid) {
		t.Fatalf("child %d terminated with code %d is still reported alive", pid, code)
	}
}

// TestKilledWriterTokenBecomesStale: a writer presence token owned by a real process
// protects while that process lives — a collector waits it out to its deadline — and
// is classified stale, so the collector proceeds, once the process is terminated.
func TestKilledWriterTokenBecomesStale(t *testing.T) {
	root := t.TempDir()
	locks := locksDirFor(root)
	owner := startLockOwner(t, root, "writer")

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, err := AcquireCollectorExclusive(ctx, root, locks, OpDoctorRepair, Owner{}); !errors.Is(err, ErrLockTimeout) {
		t.Fatalf("collector with a live writer: err = %v, want a timeout", err)
	}

	killOwner(t, owner)
	entries, err := ScanDir(root, locks, time.Now(), DefaultStaleAfter, hostname(t), ProcessAlive)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].State != EntryStale {
		t.Fatalf("killed writer's token = %+v, want one stale entry", entries)
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel2()
	lease, err := AcquireCollectorExclusive(ctx2, root, locks, OpDoctorRepair, Owner{})
	if err != nil {
		t.Fatalf("collector after the writer died: %v", err)
	}
	if err := lease.Release(); err != nil {
		t.Fatal(err)
	}
}

// TestKilledCollectorTokenIsReclaimed: a collector token owned by a real process
// blocks writers and collectors while that process lives. Once it is terminated, a
// writer proceeds past it, doctor's report state names it stale, and the next
// collector reclaims it through acquisition; while that collector holds the name, no
// writer or other collector enters.
func TestKilledCollectorTokenIsReclaimed(t *testing.T) {
	root := t.TempDir()
	locks := locksDirFor(root)
	owner := startLockOwner(t, root, "collector")

	short := func() (context.Context, context.CancelFunc) {
		return context.WithTimeout(context.Background(), 300*time.Millisecond)
	}
	ctx, cancel := short()
	defer cancel()
	if _, err := AcquirePresence(ctx, root, locks, OpCheckpoint, Owner{}); !errors.Is(err, ErrLockTimeout) {
		t.Fatalf("writer with a live collector: err = %v, want a timeout", err)
	}

	killOwner(t, owner)
	entries, err := ScanDir(root, locks, time.Now(), DefaultStaleAfter, hostname(t), ProcessAlive)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || ExclusiveLockReportState(entries[0]) != EntryStale {
		t.Fatalf("killed collector's token = %+v, want a reported stale exclusive lock", entries)
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel2()
	writer, err := AcquirePresence(ctx2, root, locks, OpCheckpoint, Owner{})
	if err != nil {
		t.Fatalf("writer past a dead collector: %v", err)
	}
	if err := writer.Release(); err != nil {
		t.Fatal(err)
	}

	repair, err := AcquireCollectorExclusive(ctx2, root, locks, OpDoctorRepair, Owner{})
	if err != nil {
		t.Fatalf("collector reclaiming a dead collector's token: %v", err)
	}
	ctx3, cancel3 := short()
	defer cancel3()
	if _, err := AcquirePresence(ctx3, root, locks, OpCheckpoint, Owner{}); !errors.Is(err, ErrLockTimeout) {
		t.Fatalf("writer while the reclaimed lock is held: err = %v, want a timeout", err)
	}
	ctx4, cancel4 := short()
	defer cancel4()
	if _, err := AcquireExclusive(ctx4, root, locks, CollectorLockName, OpGC, Owner{}); !errors.Is(err, ErrLockTimeout) {
		t.Fatalf("second collector while the reclaimed lock is held: err = %v, want a timeout", err)
	}
	if err := repair.Release(); err != nil {
		t.Fatal(err)
	}
	if got := tokenNames(t, locks); len(got) != 0 {
		t.Fatalf("locks after release = %v, want empty", got)
	}
}

func hostname(t *testing.T) string {
	t.Helper()
	h, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	return h
}
