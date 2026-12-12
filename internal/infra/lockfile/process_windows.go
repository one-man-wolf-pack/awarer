//go:build windows

package lockfile

import (
	"errors"
	"math"

	"golang.org/x/sys/windows"
)

// ProcessAlive reports whether a process with the given pid may still exist on this
// host. It returns false only on proof that it does not: OpenProcess rejecting the pid
// as invalid (no such process), or a process object that is signaled — Windows
// signals a process object when the process terminates, and a zero-time wait observes
// that without blocking. The exit code is not consulted: a process can exit with the
// value that also spells STILL_ACTIVE (259), so that value proves nothing either way.
// Everything else keeps the owner protected — an access denial, any other open or
// wait failure, and a running process that merely holds a reused pid, which this
// check cannot tell from the original owner. A non-positive pid is never alive.
//
// This is only liveness evidence for the existing file-token locks; it does not make
// them kernel locks, and nothing here identifies a process beyond its pid.
func ProcessAlive(pid int) bool {
	return processAliveVia(pid, openProcess, processSignaled, windows.CloseHandle)
}

// openProcess asks only for SYNCHRONIZE, the right a wait needs.
func openProcess(pid uint32) (windows.Handle, error) {
	return windows.OpenProcess(windows.SYNCHRONIZE, false, pid)
}

// processSignaled observes the process object without waiting: true once the process
// has terminated, false while it runs. A failed wait is an error, not an answer.
func processSignaled(h windows.Handle) (bool, error) {
	event, err := windows.WaitForSingleObject(h, 0)
	if err != nil {
		return false, err
	}
	switch event {
	case windows.WAIT_OBJECT_0:
		return true, nil
	case uint32(windows.WAIT_TIMEOUT):
		return false, nil
	default:
		return false, errors.New("lockfile: unexpected process wait result")
	}
}

// processAliveVia is ProcessAlive over injected native calls, so the outcomes that
// cannot be produced on demand (a denial, a failing wait) are decided by tests
// without privileges. Every handle open returns is closed.
func processAliveVia(pid int, open func(uint32) (windows.Handle, error), signaled func(windows.Handle) (bool, error), closeHandle func(windows.Handle) error) bool {
	if pid <= 0 {
		return false
	}
	if uint64(pid) > math.MaxUint32 {
		return true // not a Windows pid; nothing can be proved about it
	}
	h, err := open(uint32(pid))
	if err != nil {
		return !errors.Is(err, windows.ERROR_INVALID_PARAMETER)
	}
	defer func() { _ = closeHandle(h) }()
	terminated, err := signaled(h)
	if err != nil {
		return true
	}
	return !terminated
}
