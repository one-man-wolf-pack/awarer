//go:build windows

package restore

import (
	"os"
	"testing"

	domrestore "awarer/internal/domain/restore"
)

// Known Windows destination obstacles are settled by the plan both modes share: a
// selection that holds one is refused before staging, recovery publication or any
// write, even when another selected path is ready. Each refusal has a control showing
// the same shape proceeds once the obstacle is absent.

// requireRefusedUntouched applies sel and checks the whole selection was refused at
// the plan: nothing staged, no recovery observation, and the given files unchanged.
func requireRefusedUntouched(t *testing.T, h *harness, refTok string, sel domrestore.Selection, path string, reason domrestore.Reason, untouched map[string]string) {
	t.Helper()
	var n applierCounts
	h.svc.deps.Appliers = countingApplierFactory(h, &n)

	preview := h.run(t, refTok, sel, false)
	if c := preview.Result.Counts(); c.Blocked != 1 || c.Replace != 1 {
		t.Fatalf("preview counts = %+v, want the obstacle blocked beside one ready replacement", c)
	}
	requireFailure(t, preview.Result, path, reason)

	res := h.run(t, refTok, sel, true)
	if got := res.Result.Outcome(); got != domrestore.OutcomeRefused {
		t.Fatalf("apply outcome = %s (%v; failures %+v), want the whole selection refused", got, res.Result.Reasons(), res.Result.Failures())
	}
	requireFailure(t, res.Result, path, reason)
	if res.Result.Completed() != 0 || n.built != 0 || n.applied != 0 {
		t.Errorf("completed %d with %d applier(s) and %d Apply call(s); a known obstacle must stop the plan", res.Result.Completed(), n.built, n.applied)
	}
	if got := h.recoveryRecords(t); got != 0 {
		t.Errorf("a plan refusal published %d recovery observation(s)", got)
	}
	for rel, want := range untouched {
		if got := h.read(rel); got != want {
			t.Errorf("%s = %q, want it untouched (%q)", rel, got, want)
		}
	}
	h.svc.deps.Appliers = h.applierFactory()
}

func setReadOnly(t *testing.T, h *harness, rel string) {
	t.Helper()
	if err := os.Chmod(h.abs(rel), 0o444); err != nil {
		t.Fatalf("set read-only on %s: %v", rel, err)
	}
	t.Cleanup(func() { _ = os.Chmod(h.abs(rel), 0o666) })
}

func TestReadOnlyDestinationRefusesTheSelectionBeforeAnyWrite(t *testing.T) {
	h := setup(t)
	h.write("a.txt", "a1")
	h.write("ro.txt", "r1")
	id := h.checkpointNow(h.cfg)
	h.write("a.txt", "a2")
	h.write("ro.txt", "r2")
	setReadOnly(t, h, "ro.txt")

	requireRefusedUntouched(t, h, id.String(), h.selection(), "ro.txt", domrestore.ReasonPathConflict,
		map[string]string{"a.txt": "a2", "ro.txt": "r2"})

	// Ordinary control: with the attribute cleared the same selection applies.
	if err := os.Chmod(h.abs("ro.txt"), 0o666); err != nil {
		t.Fatal(err)
	}
	res := h.run(t, id.String(), h.selection(), true)
	if got := res.Result.Outcome(); got != domrestore.OutcomeApplied {
		t.Fatalf("control outcome = %s (%v)", got, res.Result.Reasons())
	}
	if h.read("a.txt") != "a1" || h.read("ro.txt") != "r1" {
		t.Errorf("control did not restore: a=%q ro=%q", h.read("a.txt"), h.read("ro.txt"))
	}
}

// TestReadOnlyAttributeAloneRefusesNoOtherShape covers what the attribute must not
// block: an unchanged read-only file, deleting one, and replacing one with a directory.
func TestReadOnlyAttributeAloneRefusesNoOtherShape(t *testing.T) {
	h := setup(t)
	h.write("a.txt", "a1")
	h.write("same.txt", "unchanged")
	setReadOnly(t, h, "same.txt")
	h.write("d/inner.txt", "inside")
	id := h.checkpointNow(h.cfg)

	h.write("a.txt", "a2")
	h.write("created.txt", "made after the checkpoint")
	setReadOnly(t, h, "created.txt")
	if err := os.RemoveAll(h.abs("d")); err != nil {
		t.Fatal(err)
	}
	h.write("d", "a file where the directory was")
	setReadOnly(t, h, "d")

	preview := h.run(t, id.String(), h.selection(), false)
	if c := preview.Result.Counts(); c.Unavailable() != 0 || c.Equal == 0 || c.DeleteFile != 1 {
		t.Fatalf("preview counts = %+v (failures %+v), want nothing blocked: no-op, deletion and directory replacement", c, preview.Result.Failures())
	}
	res := h.run(t, id.String(), h.selection(), true)
	if got := res.Result.Outcome(); got != domrestore.OutcomeApplied {
		t.Fatalf("outcome = %s (%v; failures %+v; %s)", got, res.Result.Reasons(), res.Result.Failures(), res.Diagnostic)
	}
	if h.read("a.txt") != "a1" || h.read("same.txt") != "unchanged" || h.read("d/inner.txt") != "inside" || h.exists("created.txt") {
		t.Errorf("apply did not reach the source state: a=%q same=%q created=%v", h.read("a.txt"), h.read("same.txt"), h.exists("created.txt"))
	}
}

// TestDeepLinkAncestorRefusesTheSelectionBeforeAnyWrite places a directory link two
// levels above a create. The link's target must gain nothing and the other selected
// path must stay as it is.
func TestDeepLinkAncestorRefusesTheSelectionBeforeAnyWrite(t *testing.T) {
	h := setup(t)
	h.write("a.txt", "a1")
	h.write("sub/deep/g.txt", "g1")
	id := h.checkpointNow(h.cfg)
	h.write("a.txt", "a2")
	if err := os.RemoveAll(h.abs("sub")); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, h.abs("sub")); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}

	sel := h.selection("a.txt", "sub/deep/g.txt")
	requireRefusedUntouched(t, h, id.String(), sel, "sub/deep/g.txt", domrestore.ReasonSymlinkAncestor,
		map[string]string{"a.txt": "a2"})
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Errorf("the link target holds %v (%v), want it untouched and empty", entries, err)
	}

	// Control: the path outside the link applies on its own.
	res := h.run(t, id.String(), h.selection("a.txt"), true)
	if got := res.Result.Outcome(); got != domrestore.OutcomeApplied || h.read("a.txt") != "a1" {
		t.Fatalf("control outcome = %s (%v), a.txt = %q", got, res.Result.Reasons(), h.read("a.txt"))
	}
}
