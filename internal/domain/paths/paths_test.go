package paths

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestLayoutPaths(t *testing.T) {
	root := filepath.FromSlash("/repo")
	l := New(root)

	cases := map[string]string{
		l.AwaDir():         filepath.Join(root, ".awa"),
		l.ConfigFile():     filepath.Join(root, ".awa", "config.toml"),
		l.StoreDir():       filepath.Join(root, ".awa", "store"),
		l.BlobsDir():       filepath.Join(root, ".awa", "store", "blobs"),
		l.TmpDir():         filepath.Join(root, ".awa", "store", "tmp"),
		l.CheckpointsDir(): filepath.Join(root, ".awa", "checkpoints"),
		l.RunsDir():        filepath.Join(root, ".awa", "runs"),
		l.IndexesDir():     filepath.Join(root, ".awa", "indexes"),
		l.LocksDir():       filepath.Join(root, ".awa", "locks"),
		l.LogsDir():        filepath.Join(root, ".awa", "logs"),
	}
	for got, want := range cases {
		if got != want {
			t.Errorf("path = %q, want %q", got, want)
		}
	}
	if l.Root() != root {
		t.Errorf("Root() = %q, want %q", l.Root(), root)
	}
}

func TestRequiredDirs(t *testing.T) {
	l := New(filepath.FromSlash("/repo"))
	dirs := l.RequiredDirs()

	want := []string{
		l.BlobsDir(), l.TmpDir(), l.CheckpointsDir(), l.RunsDir(),
		l.IndexesDir(), l.LocksDir(), l.LogsDir(),
	}
	if len(dirs) != len(want) {
		t.Fatalf("RequiredDirs() returned %d dirs, want %d", len(dirs), len(want))
	}
	for i := range want {
		if dirs[i] != want[i] {
			t.Errorf("RequiredDirs()[%d] = %q, want %q", i, dirs[i], want[i])
		}
	}
}

func TestConfigRelPath(t *testing.T) {
	if ConfigRelPath != ".awa/config.toml" {
		t.Errorf("ConfigRelPath = %q, want .awa/config.toml", ConfigRelPath)
	}
}

// TestEvidenceHintsNeverPrescribeDeletion is the guard behind every recovery hint.
// Users and agents follow these lines literally, and the evidence they describe is
// retained and protected across upgrades: an incompatible record needs a binary that
// reads it, and unreadable state needs a diagnosis. Neither line may turn into a
// reset recipe — deletion stays an explicit operator decision made elsewhere.
func TestEvidenceHintsNeverPrescribeDeletion(t *testing.T) {
	for name, hint := range map[string]string{
		"incompatible": IncompatibleEvidenceHint(),
		"unreadable":   UnreadableEvidenceHint(),
	} {
		for _, banned := range []string{"delete " + Dir, "rm ", "awa init", "start fresh", "reset"} {
			if strings.Contains(hint, banned) {
				t.Errorf("%s hint %q prescribes deletion (%q)", name, hint, banned)
			}
		}
		if !strings.Contains(hint, "newer awa") {
			t.Errorf("%s hint %q does not name a newer awa as the answer to a newer format", name, hint)
		}
	}
	if !strings.Contains(UnreadableEvidenceHint(), "awa doctor") {
		t.Errorf("unreadable hint %q does not point at awa doctor", UnreadableEvidenceHint())
	}
}
