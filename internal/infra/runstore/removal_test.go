package runstore_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"awarer/internal/domain/runcache"
	"awarer/internal/infra/fsx"
)

// TestDeleteProceedsWhileItsOutputIsBeingReplayed holds a run's verified stdout open
// — as a concurrent run show or cache hit does — while another invocation deletes the
// run. The deletion must complete rather than fail on the open payload or leave half
// an entry behind, and the replay must still deliver the exact bytes it verified.
func TestDeleteProceedsWhileItsOutputIsBeingReplayed(t *testing.T) {
	r, _, h := newStore(t)
	entry := storeRun(t, r, h, "replayed", "replayed bytes", "", 1<<20)
	replay, err := r.OpenStdout(entry.ID)
	if err != nil {
		t.Fatalf("OpenStdout: %v", err)
	}
	defer func() { _ = replay.Close() }()

	if err := r.Delete(entry.ID); err != nil {
		t.Fatalf("Delete while the output is replayed: %v", err)
	}
	if _, err := r.Get(entry.ID); !errors.Is(err, runcache.ErrNotFound) {
		t.Errorf("Get after delete err = %v, want ErrNotFound", err)
	}
	if _, ok, err := r.Lookup(entry.Key); err != nil || ok {
		t.Errorf("Lookup after delete = (ok %v, err %v), want a clean miss", ok, err)
	}
	got, err := io.ReadAll(replay)
	if err != nil || string(got) != "replayed bytes" {
		t.Errorf("replay after delete = %q, %v; want the verified bytes", got, err)
	}
}

// TestRefreshProceedsWhileThePointerIsBeingRead holds the key pointer open — as a
// concurrent Lookup for the same command does — while a second run of that command
// commits and replaces the pointer. The commit must succeed rather than roll its
// entry back, the held reader must finish the old pointer, and a fresh Lookup must
// resolve the new run.
func TestRefreshProceedsWhileThePointerIsBeingRead(t *testing.T) {
	r, layout, h := newStore(t)
	first := storeRun(t, r, h, "same-command", "first", "", 1<<20)
	ptrDir := filepath.Join(layout.RunsDir(), "keys", "blake3", first.Key.Hex()[:2])
	held, err := fsx.OpenRemovableNoFollowAt(ptrDir, first.Key.Hex()+".json")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Close() }()

	second := storeRun(t, r, h, "same-command", "second", "", 1<<20)
	if second.Key != first.Key {
		t.Fatalf("fixture runs have distinct keys")
	}
	old, err := io.ReadAll(held)
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(old) || !bytes.Contains(old, []byte(first.ID.String())) {
		t.Errorf("held reader read %q, want the complete pointer to %s", old, first.ID)
	}
	got, ok, err := r.Lookup(first.Key)
	if err != nil || !ok || got.Entry().ID != second.ID {
		t.Fatalf("Lookup after refresh = (%v, ok %v, err %v), want the second run %s", got.Entry().ID, ok, err, second.ID)
	}
	if _, err := r.Get(first.ID); err != nil {
		t.Errorf("first run after refresh: %v, want it kept as history", err)
	}
	ents, err := os.ReadDir(ptrDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 1 {
		t.Errorf("pointer shard holds %v, want only the pointer", ents)
	}
}
