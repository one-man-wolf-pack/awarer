package doctor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"awarer/internal/domain/checkpoint"
	dom "awarer/internal/domain/doctor"
	"awarer/internal/domain/worktree"
	"awarer/internal/infra/blake3hash"
	"awarer/internal/infra/blobstore"
	"awarer/internal/infra/checkpointjson"
	"awarer/internal/infra/manifestjsonl"
)

// storeMissingManifestErr is the error the manifest store itself raises for a gone
// payload, so the classifier is exercised against its real producer.
func storeMissingManifestErr(t *testing.T) error {
	t.Helper()
	root := t.TempDir()
	_, err := manifestjsonl.Stream{
		Root:    root,
		Abs:     filepath.Join(root, "manifest.jsonl"),
		Label:   "checkpoint test",
		Corrupt: func(e error) error { return fmt.Errorf("%w: %v", checkpoint.ErrCorruptStore, e) },
	}.Open(context.Background())
	if err == nil {
		t.Fatal("opening an absent manifest succeeded")
	}
	return err
}

func TestClassifyManifestErrUsesTypedMissingIdentity(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want dom.FindingCode
	}{
		{"store missing payload, wrapped", fmt.Errorf("doctor: %w", storeMissingManifestErr(t)), dom.CodeCheckpointMissingManifest},
		{"wrapped sentinel", fmt.Errorf("read: %w", worktree.ErrManifestMissing), dom.CodeCheckpointMissingManifest},
		{"corruption whose prose says missing", fmt.Errorf("%w: checkpoint x manifest is missing", checkpoint.ErrCorruptStore), dom.CodeCheckpointManifestCorrupt},
		{"untyped error whose prose says missing", errors.New("checkpoint x manifest is missing"), dom.CodeCheckpointManifestCorrupt},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, msg := classifyManifestErr(tc.err); got != tc.want {
				t.Fatalf("classifyManifestErr(%v) = %s (%q), want %s", tc.err, got, msg, tc.want)
			}
		})
	}
}

func TestMissingManifestReportedAsMissing(t *testing.T) {
	e := newEnv(t)
	h := e.checkpointWith(t, e.cfg, map[string]string{"calc.go": "package calc"})
	layout, _ := e.project.Paths()
	if err := os.Remove(filepath.Join(layout.CheckpointsDir(), h.ID.String(), "manifest.jsonl")); err != nil {
		t.Fatal(err)
	}

	res := e.run(t, noGit(), Request{})
	if got := findingsByCode(res, dom.CodeCheckpointMissingManifest); len(got) != 1 {
		t.Fatalf("want one checkpoint-missing-manifest, got %+v", res.Findings())
	}
	if got := findingsByCode(res, dom.CodeCheckpointManifestCorrupt); len(got) != 0 {
		t.Fatalf("a missing manifest is also reported as corrupt: %+v", got)
	}
}

// The substituted digest names content that is not in the store, so trusting the
// unverified entry would report a missing blob and hide the manifest damage.
func TestSubstitutedManifestDigestIsManifestCorruptionNotMissingBlob(t *testing.T) {
	e := newEnv(t)
	h := e.checkpointWith(t, e.cfg, map[string]string{"calc.go": "package calc"})
	layout, _ := e.project.Paths()
	original := blobEntryFor(t, checkpointjson.NewRepo(layout), h.ID, "calc.go").Content.String()
	substitute, err := blake3hash.New().HashReader(strings.NewReader("package absent"))
	if err != nil {
		t.Fatal(err)
	}
	if present, err := blobstore.New(layout, blake3hash.New()).Has(substitute); err != nil || present {
		t.Fatalf("fixture: substitute blob present=%v err=%v, want absent", present, err)
	}

	manifestPath := filepath.Join(layout.CheckpointsDir(), h.ID.String(), "manifest.jsonl")
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(data), original); n != 1 {
		t.Fatalf("fixture: original digest occurs %d times", n)
	}
	overwrite(t, manifestPath, strings.Replace(string(data), original, substitute.String(), 1))

	res := e.run(t, noGit(), Request{})
	if got := findingsByCode(res, dom.CodeCheckpointManifestCorrupt); len(got) != 1 || !strings.Contains(got[0].Message(), "tree hash") {
		t.Fatalf("want one tree-hash checkpoint-manifest-corrupt, got %+v", res.Findings())
	}
	if got := findingsByCode(res, dom.CodeCheckpointMissingBlob); len(got) != 0 {
		t.Fatalf("missing-blob drawn from an unverified manifest: %+v", got)
	}
}
