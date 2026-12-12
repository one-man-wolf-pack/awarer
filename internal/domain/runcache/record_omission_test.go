package runcache_test

import (
	"slices"
	"testing"

	"awarer/internal/domain/runcache"
)

func TestRecordEffectOmissionsNormalizeAndRefuse(t *testing.T) {
	got, err := runcache.NewRecordEffectOmissions([]string{"b/x", "a", "b/x"})
	if err != nil || !slices.Equal(got.Dirs, []string{"a", "b/x"}) {
		t.Fatalf("got %v, %v; want sorted, deduplicated dirs", got.Dirs, err)
	}
	if empty, err := runcache.NewRecordEffectOmissions(nil); err != nil || !empty.Empty() {
		t.Fatalf("empty = %v, %v", empty, err)
	}
	for _, bad := range []string{"", ".", "..", "/abs", "a/", "a//b", "a/./b", ".git", "x/.awa/y", `a\b`, " a"} {
		if _, err := runcache.NewRecordEffectOmissions([]string{bad}); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}
