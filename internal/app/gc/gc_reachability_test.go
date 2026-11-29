package gc

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"awarer/internal/domain/checkpoint"
	doctordom "awarer/internal/domain/doctor"
	gcdom "awarer/internal/domain/gc"
	"awarer/internal/domain/hashing"
	"awarer/internal/domain/worktree"
	"awarer/internal/infra/blake3hash"
	"awarer/internal/infra/blobstore"
	"awarer/internal/infra/checkpointjson"
	"awarer/internal/scantest"
)

const (
	reachLiveBytes   = "package live // LIVE-REFERENCED"
	reachOrphanBytes = "package orphan // ORPHANED"
)

// reachFixture is a store with one retained checkpoint referencing the live blob and
// one blob no record references at all, so a healthy plan has exactly one genuine
// sweep target and a withheld sweep is distinguishable from one that found nothing.
type reachFixture struct {
	e        *env
	latest   checkpoint.CheckpointHeader
	live     string
	orphan   string
	manifest string
	now      time.Time
}

func newReachFixture(t *testing.T) reachFixture {
	t.Helper()
	e := newEnv(t)
	t0 := time.Unix(1_700_000_000, 0).UTC()
	e.writeFiles(t, map[string]string{"live.go": reachLiveBytes, "orphan.go": reachOrphanBytes})
	first := e.checkpointAt(t, t0)
	e.removeFile(t, "orphan.go")
	latest := e.checkpointAt(t, t0.Add(500*time.Second))

	layout, _ := e.project.Paths()
	if err := checkpointjson.NewRepo(layout).Delete(first.ID); err != nil {
		t.Fatalf("delete first checkpoint: %v", err)
	}
	f := reachFixture{
		e:        e,
		latest:   latest,
		live:     contentHashOf(t, reachLiveBytes).String(),
		orphan:   contentHashOf(t, reachOrphanBytes).String(),
		manifest: filepath.Join(layout.CheckpointsDir(), latest.ID.String(), "manifest.jsonl"),
		now:      t0.Add(2000 * time.Second),
	}
	refs := e.referencedBlobHashes(t, latest.ID)
	if !refs[f.live] || refs[f.orphan] {
		t.Fatalf("fixture: latest must reference live and not orphan; refs=%v", refs)
	}
	if !e.blobsPresent(t, map[string]bool{f.live: true, f.orphan: true}) {
		t.Fatal("fixture: both blobs must be stored")
	}
	return f
}

func contentHashOf(t *testing.T, s string) hashing.ContentHash {
	t.Helper()
	h, err := blake3hash.New().HashReader(strings.NewReader(s))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func (f reachFixture) rewriteManifest(t *testing.T, edit func(string) string) {
	t.Helper()
	data, err := os.ReadFile(f.manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(f.manifest); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.manifest, []byte(edit(string(data))), 0o644); err != nil {
		t.Fatal(err)
	}
}

// substituteLiveDigest replaces the live entry's digest with another well-formed one,
// leaving every line, the record count and the header untouched.
func (f reachFixture) substituteLiveDigest(t *testing.T) {
	t.Helper()
	other := contentHashOf(t, "package live // SUBSTITUTED").String()
	f.rewriteManifest(t, func(s string) string {
		if n := strings.Count(s, f.live); n != 1 {
			t.Fatalf("fixture: live digest occurs %d times in the manifest", n)
		}
		return strings.Replace(s, f.live, other, 1)
	})
}

// rawDrain reads the manifest the way an unverified consumer would: parsing, order and
// the header's record count only.
func (f reachFixture) rawDrain(t *testing.T) (int, error) {
	t.Helper()
	layout, _ := f.e.project.Paths()
	stream, err := checkpointjson.NewRepo(layout).OpenManifest(f.latest.ID)
	if err != nil {
		return 0, err
	}
	cur, err := stream.Open(context.Background())
	if err != nil {
		return 0, err
	}
	defer func() { _ = cur.Close() }()
	n := 0
	for cur.Next() {
		n++
	}
	return n, cur.Err()
}

func (f reachFixture) blobBytes(t *testing.T, h string) string {
	t.Helper()
	ch, err := hashing.ParseContentHash(h)
	if err != nil {
		t.Fatal(err)
	}
	layout, _ := f.e.project.Paths()
	rc, err := blobstore.New(layout, blake3hash.New()).Open(ch)
	if err != nil {
		t.Fatalf("open blob %s: %v", h, err)
	}
	defer func() { _ = rc.Close() }()
	data, err := io.ReadAll(rc)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func reqDryRunKeepLast(t *testing.T, n int) gcdom.GCRequest {
	t.Helper()
	r, err := gcdom.NewGCRequest(true, gcdom.FilterAll, n, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func hasCandidate(pl gcdom.GCPlan, kind gcdom.CandidateKind, action gcdom.CandidateAction, reason gcdom.RetentionReason, id string) bool {
	for _, c := range pl.Candidates() {
		if c.Kind() == kind && c.Action() == action && c.Reason() == reason && c.ID() == id {
			return true
		}
	}
	return false
}

func TestHealthyStoreSweepsOnlyTheOrphanBlob(t *testing.T) {
	f := newReachFixture(t)

	pl := f.e.plan(t, f.now, nil, reqDryRunKeepLast(t, 1))
	if pl.Blocked() {
		t.Fatalf("healthy plan is blocked: %+v", pl.Candidates())
	}
	if got := blobDeleteHashes(pl); len(got) != 1 || !got[f.orphan] {
		t.Fatalf("planned blob deletions = %v, want only the orphan %s", got, f.orphan)
	}
	if !hasCandidate(pl, gcdom.KindBlob, gcdom.ActionRetain, gcdom.ReasonBlobReferenced, f.live) {
		t.Fatalf("live blob is not retained as referenced: %+v", pl.Candidates())
	}

	res := f.e.collect(t, f.now, nil, reqKeepLast(t, 1))
	if es := res.ExecSummary(); es.Failed != 0 || es.Deleted != 1 {
		t.Fatalf("collect summary = %+v, want exactly the orphan deleted", es)
	}
	if f.e.blobsPresent(t, map[string]bool{f.orphan: true}) {
		t.Fatal("the orphan blob survived a healthy collect")
	}
	if got := f.blobBytes(t, f.live); got != reachLiveBytes {
		t.Fatalf("live blob bytes = %q after collect", got)
	}
}

func TestUnverifiedRetainedManifestWithholdsTheSweep(t *testing.T) {
	for _, tc := range []struct {
		name    string
		corrupt func(t *testing.T, f reachFixture)
		doctor  doctordom.FindingCode
	}{
		{
			name:    "substituted digest with unchanged count",
			corrupt: func(t *testing.T, f reachFixture) { f.substituteLiveDigest(t) },
			doctor:  doctordom.CodeCheckpointManifestCorrupt,
		},
		{
			name: "malformed row",
			corrupt: func(t *testing.T, f reachFixture) {
				f.rewriteManifest(t, func(string) string { return "{ not a record\n" })
			},
			doctor: doctordom.CodeCheckpointManifestCorrupt,
		},
		{
			name: "truncated below the declared count",
			corrupt: func(t *testing.T, f reachFixture) {
				f.rewriteManifest(t, func(s string) string {
					lines := strings.SplitAfter(strings.TrimSuffix(s, "\n"), "\n")
					return strings.Join(lines[:len(lines)-1], "")
				})
			},
			doctor: doctordom.CodeCheckpointManifestCorrupt,
		},
		{
			name: "missing",
			corrupt: func(t *testing.T, f reachFixture) {
				if err := os.Remove(f.manifest); err != nil {
					t.Fatal(err)
				}
			},
			doctor: doctordom.CodeCheckpointMissingManifest,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReachFixture(t)
			tc.corrupt(t, f)
			id := f.latest.ID.String()

			assertWithheld := func(label string, pl gcdom.GCPlan) {
				t.Helper()
				if !pl.StateActionBlocked() {
					t.Errorf("%s: plan is not state-action blocked", label)
				}
				if !hasCandidate(pl, gcdom.KindCheckpoint, gcdom.ActionBlocked, gcdom.ReasonCheckpointCorrupt, id) {
					t.Errorf("%s: no checkpoint-corrupt obstruction for %s: %+v", label, f.latest.ID.Short(), pl.Candidates())
				}
				if got := blobDeleteHashes(pl); len(got) != 0 {
					t.Errorf("%s: plan advertises blob deletions %v from unverified reachability", label, got)
				}
			}
			assertWithheld("plan", f.e.plan(t, f.now, nil, reqDryRunKeepLast(t, 1)))
			dry := f.e.collect(t, f.now, nil, reqDryRunKeepLast(t, 1))
			assertWithheld("dry-run collect", dry.Plan())

			res := f.e.collect(t, f.now, nil, reqKeepLast(t, 1))
			assertWithheld("apply collect", res.Plan())
			if n := len(res.Deletions()); n != 0 {
				t.Errorf("apply deleted %d candidates", n)
			}
			if !f.e.blobsPresent(t, map[string]bool{f.live: true, f.orphan: true}) {
				t.Fatal("a blob was swept on unverified reachability")
			}
			if got := f.blobBytes(t, f.live); got != reachLiveBytes {
				t.Errorf("originally referenced bytes changed: %q", got)
			}

			dr := f.e.doctorResult(t, f.now)
			if !hasFinding(dr, tc.doctor) {
				t.Errorf("doctor findings = %v, want %s", findingCodes(dr), tc.doctor)
			}
			if hasFinding(dr, doctordom.CodeCheckpointMissingBlob) {
				t.Errorf("doctor drew missing-blob conclusions from an unverified manifest: %v", findingCodes(dr))
			}
		})
	}
}

// The substitution is only a witness if an unverified read accepts it: parsing,
// ordering and the declared count all pass, so tree identity alone rejects it.
func TestSubstitutedDigestPassesUnverifiedRead(t *testing.T) {
	f := newReachFixture(t)
	f.substituteLiveDigest(t)
	n, err := f.rawDrain(t)
	if err != nil || n != f.latest.RecordCount {
		t.Fatalf("raw drain = %d records, err %v; want %d, nil", n, err, f.latest.RecordCount)
	}
}

func TestMarkStoredBlobsReportsTerminalReadFailureAfterCompleteRow(t *testing.T) {
	stored, err := worktree.NewRegularEntry(mustRel(t, "a.go"), contentHashOf(t, "a"), worktree.StorageBlob,
		worktree.StatSignature{Size: 1, MtimeNs: 1, Mode: 0o644}, worktree.TraversalInfo{})
	if err != nil {
		t.Fatal(err)
	}
	errRead := errors.New("injected terminal read failure")
	cur := &endsInErr{ManifestCursor: scantest.CanonicalCursor([]worktree.Entry{stored}, nil), err: errRead}
	marked := map[string]bool{}
	if err := markStoredBlobs(cur, marked); !errors.Is(err, errRead) {
		t.Fatalf("markStoredBlobs err = %v, want the terminal read failure", err)
	}
	if !marked[stored.Content.String()] {
		t.Fatal("a complete row delivered before the failure must still be conservatively marked")
	}
}

type endsInErr struct {
	worktree.ManifestCursor
	err error
}

func (c *endsInErr) Err() error { return c.err }

func mustRel(t *testing.T, s string) worktree.RelPath {
	t.Helper()
	p, err := worktree.ParseRelPath(s)
	if err != nil {
		t.Fatal(err)
	}
	return p
}
