package runstore_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"awarer/internal/domain/runcache"
)

func recordOnlyWithOmissions(t *testing.T, dirs ...string) func(*runcache.RunEntry) {
	t.Helper()
	om, err := runcache.NewRecordEffectOmissions(dirs)
	if err != nil {
		t.Fatal(err)
	}
	reuse, err := runcache.RecordOnly(runcache.ReasonRecordOnly)
	if err != nil {
		t.Fatal(err)
	}
	return func(e *runcache.RunEntry) {
		e.Decision = runcache.CacheDecision{Cacheable: false, Reason: runcache.ReasonRecordOnly.String()}
		e.Reuse = reuse
		e.RecordEffectOmissions = om
	}
}

func TestRecordEffectOmissionsRoundTripOnTheCurrentGeneration(t *testing.T) {
	r, layout, h := newStore(t)
	entry := storeRunWith(t, r, h, keyInputFor(h, "omit"), "out", "", 1<<20, unchangedObs(), recordOnlyWithOmissions(t, "build/gen", "build/gen", "dist/a"))
	got, err := r.Get(entry.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !slices.Equal(got.RecordEffectOmissions.Dirs, []string{"build/gen", "dist/a"}) {
		t.Fatalf("omissions = %v", got.RecordEffectOmissions.Dirs)
	}
	if got.KeyInput.Validation != nil {
		t.Fatal("a recording-only omission surfaced as a validation policy")
	}
	if _, ok, err := r.Lookup(entry.Key); err != nil || ok {
		t.Fatalf("Lookup = (%v, %v): a reduced recording must publish no reusable pointer", ok, err)
	}
	meta := readFile(t, metaPathOf(t, layout.RunsDir(), entry.ID))
	if !strings.Contains(meta, `"schema_version": 5`) || !strings.Contains(meta, `"record_effect_omissions"`) {
		t.Fatalf("metadata is not the identified current generation:\n%s", meta)
	}
}

func TestRecordEffectOmissionsCannotBeReusable(t *testing.T) {
	r, _, h := newStore(t)
	om, err := runcache.NewRecordEffectOmissions([]string{"build/gen"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = commitRunWith(t, r, h, keyInputFor(h, "reusable"), "out", "", 1<<20, unchangedObs(), func(e *runcache.RunEntry) {
		e.RecordEffectOmissions = om
	})
	if err == nil {
		t.Fatal("a reusable entry carrying record-only effect omissions was published")
	}
}

func TestRecordEffectOmissionRecordsRejectTampering(t *testing.T) {
	cases := map[string]func(string) string{
		"a predecessor generation cannot carry omissions": func(d string) string {
			return strings.Replace(d, `"schema_version": 5`, `"schema_version": 4`, 1)
		},
		"an empty set": func(d string) string {
			return strings.Replace(d, `"build/gen"`, ``, 1)
		},
		"a protected directory": func(d string) string {
			return strings.Replace(d, `"build/gen"`, `".git/x"`, 1)
		},
		"a reusable reuse state": func(d string) string {
			d = strings.Replace(d, `"kind": "record-only"`, `"kind": "reusable"`, 1)
			return strings.Replace(d, `"reason": "record-only"`, `"reason": ""`, 1)
		},
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			r, layout, h := newStore(t)
			entry := storeRunWith(t, r, h, keyInputFor(h, "tamper"), "out", "", 1<<20, unchangedObs(), recordOnlyWithOmissions(t, "build/gen"))
			meta := metaPathOf(t, layout.RunsDir(), entry.ID)
			before := readFile(t, meta)
			editMeta(t, meta, edit)
			if readFile(t, meta) == before {
				t.Fatal("the edit did not apply")
			}
			if _, err := r.Get(entry.ID); !errors.Is(err, runcache.ErrCorruptStore) {
				t.Fatalf("Get = %v, want corruption", err)
			}
		})
	}
}

func TestProbesPredecessorGenerationStaysReadable(t *testing.T) {
	r, layout, h := newStore(t)
	entry := storeProbed(t, r, h)
	editMeta(t, metaPathOf(t, layout.RunsDir(), entry.ID), func(d string) string {
		return strings.Replace(d, `"schema_version": 5`, `"schema_version": 4`, 1)
	})
	got, err := r.Get(entry.ID)
	if err != nil {
		t.Fatalf("a schema-4 run is unreadable: %v", err)
	}
	if !got.RecordEffectOmissions.Empty() {
		t.Fatal("a predecessor run acquired record-only effect omissions")
	}
	if !slices.Equal(got.PostRunFacts, entry.PostRunFacts) {
		t.Fatal("a schema-4 run lost its identity facts")
	}
}
