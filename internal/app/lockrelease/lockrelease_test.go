package lockrelease

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

func TestSplitSeparatesTheOperationsFailureFromReleaseFailures(t *testing.T) {
	primary := fmt.Errorf("publishing: %w", context.Canceled)
	first, second := errors.New("token busy"), errors.New("collector busy")

	if rel, p := Split(nil); p != nil || rel != nil {
		t.Errorf("Split(nil) = %v, %v", p, rel)
	}
	if rel, p := Split(primary); p != primary || rel != nil {
		t.Errorf("Split(primary) = %v, %v; want it unchanged", p, rel)
	}
	if got := Join(primary, nil); got != primary {
		t.Errorf("Join with no release failure = %v, want the primary unchanged", got)
	}

	rel, p := Split(Join(nil, first))
	if p != nil || len(rel) != 1 || !errors.Is(rel[0], first) {
		t.Errorf("release-only Split = %v, %v", p, rel)
	}

	rel, p = Split(Join(Join(primary, first), second))
	if p != primary {
		t.Errorf("primary = %v, want %v kept intact", p, primary)
	}
	if len(rel) != 2 || !errors.Is(rel[0], first) || !errors.Is(rel[1], second) {
		t.Errorf("releases = %v, want both in join order", rel)
	}

	// A multi-error the operation built itself is its own failure, not a split point.
	own := fmt.Errorf("a: %w; b: %w", errors.New("x"), errors.New("y"))
	if _, p := Split(Join(own, first)); p != own {
		t.Errorf("primary multi-error = %v, want it kept whole", p)
	}
}
