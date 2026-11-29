//go:build !windows

package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"awarer/internal/domain/blob"
	"awarer/internal/domain/hashing"
)

// sigintAtBlob is the checkpoint's real blob store with a stage hook: once the at-th
// blob is stored it sends this process a real SIGINT and waits for the signal to
// cancel the root context, exactly as main's signal.NotifyContext would. after counts
// the materializations that still happen once the interrupt has landed.
type sigintAtBlob struct {
	blob.Store
	ctx          context.Context
	at, calls    int
	after        int
	signalLanded bool
}

func (b *sigintAtBlob) Materialize(expected hashing.ContentHash, open func() (io.ReadCloser, error)) (blob.BlobRef, bool, error) {
	b.calls++
	if b.signalLanded {
		b.after++
	}
	ref, wrote, err := b.Store.Materialize(expected, open)
	if b.calls == b.at {
		if kerr := syscall.Kill(os.Getpid(), syscall.SIGINT); kerr != nil {
			return ref, wrote, fmt.Errorf("sending SIGINT: %w", kerr)
		}
		select {
		case <-b.ctx.Done():
			b.signalLanded = true
		case <-time.After(30 * time.Second):
			return ref, wrote, fmt.Errorf("SIGINT did not cancel the root context")
		}
	}
	return ref, wrote, err
}

// TestCheckpointSIGINTDuringMaterializationExitsInterrupted delivers a real SIGINT
// through the same signal-to-context wiring the awa binary uses, while the completed
// scan's blobs are being stored. The command exits 130, stores no blob after the
// signal, and publishes no checkpoint: the baseline is still the only one, and latest.
func TestCheckpointSIGINTDuringMaterializationExitsInterrupted(t *testing.T) {
	root := initProject(t)
	writeFile(t, root, "base.txt", "base\n")
	if code, _, stderr := run("checkpoint", "--root", root, "-m", "baseline"); code != int(ExitSuccess) {
		t.Fatalf("baseline checkpoint exit = %d, stderr = %q", code, stderr)
	}
	for i := range 8 {
		writeFile(t, root, fmt.Sprintf("f%d.txt", i), fmt.Sprintf("fresh %d\n", i))
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	hook := &sigintAtBlob{ctx: ctx, at: 2}
	prev := checkpointBlobStore
	checkpointBlobStore = func(s blob.Store) blob.Store { hook.Store = s; return hook }
	t.Cleanup(func() { checkpointBlobStore = prev })

	var stdout, stderr bytes.Buffer
	code := Run(ctx, []string{"checkpoint", "--root", root, "-m", "interrupted"}, &stdout, &stderr)
	if !hook.signalLanded {
		t.Fatalf("the SIGINT never landed during materialization (calls = %d); stderr = %q", hook.calls, stderr.String())
	}
	if code != int(ExitInterrupted) {
		t.Fatalf("exit = %d, want ExitInterrupted (%d); stderr = %q", code, ExitInterrupted, stderr.String())
	}
	if hook.after != 0 {
		t.Fatalf("%d blob(s) were stored after the SIGINT", hook.after)
	}
	if stdout.Len() != 0 {
		t.Errorf("interrupted checkpoint printed a result: %q", stdout.String())
	}
	headers, err := filepath.Glob(filepath.Join(root, ".awa", "checkpoints", "*", "header.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(headers) != 1 {
		t.Fatalf("committed checkpoints = %v, want only the baseline", headers)
	}
	code, out, errOut := run("log", "--root", root, "-n", "1")
	if code != int(ExitSuccess) || !bytes.Contains([]byte(out), []byte("baseline")) {
		t.Fatalf("latest is no longer the baseline: exit %d\n%s%s", code, out, errOut)
	}
}
