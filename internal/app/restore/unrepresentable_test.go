package restore

import (
	"context"
	"errors"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"awarer/internal/domain/checkpoint"
	domrestore "awarer/internal/domain/restore"
	"awarer/internal/domain/worktree"
	"awarer/internal/infra/checkpointjson"
	"awarer/internal/scantest"
)

// A checkpoint recorded on Unix may hold a name with a literal backslash. Read on
// Windows, that spelling stays exactly as recorded, but the host cannot address it:
// a backslash is its separator, and acting on the name would reach the slash path it
// resembles. Restore must refuse any selection that depends on such a path before it
// touches the worktree; on Unix the same evidence restores exactly.

const (
	recordedLeaf   = `back\slash.txt`
	recordedNested = `d/x\y`
)

// unixRecordedCheckpoint records an ordinary checkpoint, then republishes its records
// with two Unix-only spellings added, each a copy of tmpl.txt's verified entry so its
// blob is already stored. The result is the evidence a Unix producer would have kept.
func (h *harness) unixRecordedCheckpoint(extra ...string) checkpoint.CheckpointID {
	h.t.Helper()
	h.write("back/slash.txt", "source slash")
	h.write("d/inner.txt", "source inner")
	h.write("e/keep.txt", "keep")
	h.write("tmpl.txt", "source backslash")
	base := h.checkpointNow(h.cfg)

	repo := checkpointjson.NewRepo(h.layout)
	header, err := repo.Header(base)
	if err != nil {
		h.t.Fatalf("header: %v", err)
	}
	stream, err := repo.OpenManifest(base)
	if err != nil {
		h.t.Fatalf("open manifest: %v", err)
	}
	cur, err := stream.Open(context.Background())
	if err != nil {
		h.t.Fatalf("open cursor: %v", err)
	}
	var entries []worktree.Entry
	var tmpl worktree.Entry
	for cur.Next() {
		e, ok := cur.Record().Entry()
		if !ok {
			h.t.Fatalf("unexpected skipped record %s", cur.Record().Path())
		}
		entries = append(entries, e)
		if e.Path.String() == "tmpl.txt" {
			tmpl = e
		}
	}
	if err := cur.Err(); err != nil {
		h.t.Fatalf("cursor: %v", err)
	}
	_ = cur.Close()
	for _, raw := range append([]string{recordedLeaf, recordedNested}, extra...) {
		p, err := worktree.ParseRecordedRelPath(raw)
		if err != nil {
			h.t.Fatalf("recorded path %q: %v", raw, err)
		}
		e, err := worktree.NewRegularEntry(p, tmpl.Content, tmpl.Storage, tmpl.Stat, worktree.TraversalInfo{})
		if err != nil {
			h.t.Fatalf("entry %q: %v", raw, err)
		}
		entries = append(entries, e)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path.Less(entries[j].Path) })

	h.checkpointClock = h.checkpointClock.Add(time.Minute)
	id, err := checkpoint.NewCheckpointID(strings.NewReader(strings.Repeat("u", 20)))
	if err != nil {
		h.t.Fatalf("checkpoint id: %v", err)
	}
	build := checkpoint.CheckpointBuild{
		ID: id, CreatedAt: h.checkpointClock, Root: header.Root, CommandCwd: header.CommandCwd,
		AwaVersion: header.AwaVersion, ScanConfigHash: header.ScanConfigHash,
		CheckpointPolicyHash: header.CheckpointPolicyHash, TrustMode: header.TrustMode,
		OmittedStatFields: header.OmittedStatFields,
	}
	if _, err := repo.PutManifest(context.Background(), build, scantest.CanonicalStream(entries, nil), scantest.FrontierStream()); err != nil {
		h.t.Fatalf("PutManifest: %v", err)
	}

	h.write("back/slash.txt", "current slash")
	h.write("d/inner.txt", "current inner")
	return id
}

func (h *harness) runErr(refTok string, sel domrestore.Selection, apply bool) (Result, error) {
	return h.svc.Run(context.Background(), Request{
		Project: h.project, Config: h.cfg, Ref: h.ref(refTok), Selection: sel, Apply: apply,
	})
}

func TestRestoreRefusesAPathTheHostCannotRepresent(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only a Windows host reads a backslash as its separator")
	}
	for name, c := range map[string]struct {
		sel     []string
		extra   []string
		want    string
		problem string
	}{
		"--all":                        {want: recordedLeaf},
		"a directory holding it":       {sel: []string{"d"}, want: recordedNested},
		"--all over a drive-like name": {extra: []string{"C:/v"}, want: "C:/v", problem: "colon"},
		"a reserved device name":       {sel: []string{"e"}, extra: []string{"e/CON"}, want: "e/CON", problem: "reserved Windows device name"},
		"a name Windows would shorten": {sel: []string{"e"}, extra: []string{"e/trail."}, want: "e/trail.", problem: "ends in a dot or space"},
		"a forbidden character":        {sel: []string{"e"}, extra: []string{"e/what?"}, want: "e/what?", problem: "does not allow"},
	} {
		t.Run(name, func(t *testing.T) {
			h := setup(t)
			id := h.unixRecordedCheckpoint(c.extra...)
			before := snapshotTree(t, h.root)
			for _, apply := range []bool{false, true} {
				_, err := h.runErr(id.String(), h.selection(c.sel...), apply)
				if !errors.Is(err, errUnrepresentablePath) {
					t.Fatalf("apply=%v: err = %v, want the unrepresentable-path refusal", apply, err)
				}
				t.Logf("apply=%v refusal: %v", apply, err)
				if msg := err.Error(); !strings.Contains(msg, strconv.Quote(c.want)) || !strings.Contains(msg, c.problem) {
					t.Errorf("apply=%v: refusal %q does not quote %q and name %q", apply, msg, c.want, c.problem)
				}
			}
			if after := snapshotTree(t, h.root); after != before {
				t.Errorf("a refused restore changed the worktree:\nbefore:\n%s\nafter:\n%s", before, after)
			}
			if got := h.read("back/slash.txt"); got != "current slash" {
				t.Errorf("the slash-named path changed: %q", got)
			}
			if n := h.recoveryRecords(t); n != 0 {
				t.Errorf("a refused restore published %d recovery record(s)", n)
			}
		})
	}
}

// TestRestoreOfRepresentablePathsIgnoresTheOtherSpelling is the control on every host:
// a selection that does not depend on the backslash spelling restores normally.
func TestRestoreOfRepresentablePathsIgnoresTheOtherSpelling(t *testing.T) {
	h := setup(t)
	id := h.unixRecordedCheckpoint()
	res := h.run(t, id.String(), h.selection("back/slash.txt"), true)
	if got := res.Result.Outcome(); got != domrestore.OutcomeApplied {
		t.Fatalf("outcome = %s (%v)", got, res.Result.Reasons())
	}
	if got := h.read("back/slash.txt"); got != "source slash" {
		t.Errorf("back/slash.txt = %q, want source slash", got)
	}
	if got := h.read("d/inner.txt"); got != "current inner" {
		t.Errorf("an unselected path changed: %q", got)
	}
}

// TestRestoreOnUnixRecreatesTheRecordedSpellings proves the same evidence restores
// exactly where the names are legal.
func TestRestoreOnUnixRecreatesTheRecordedSpellings(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the recorded spellings are not names on Windows")
	}
	h := setup(t)
	id := h.unixRecordedCheckpoint()
	res := h.run(t, id.String(), h.selection(), true)
	if got := res.Result.Outcome(); got != domrestore.OutcomeApplied {
		t.Fatalf("outcome = %s (%v)", got, res.Result.Reasons())
	}
	for rel, want := range map[string]string{
		recordedLeaf: "source backslash", recordedNested: "source backslash",
		"back/slash.txt": "source slash", "d/inner.txt": "source inner",
	} {
		if got := h.read(rel); got != want {
			t.Errorf("%s = %q, want %q", rel, got, want)
		}
	}
}
