package acceptance

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestProjectReachedThroughAnAliasObservesTheRealTree runs checkpoint and changes
// against a project whose root is spelled through a symlinked alias — once as the
// working directory, once as --root from somewhere else. The alias is only a spelling:
// every physical file must still be observed, so the unchanged tree reads unchanged, a
// checkpoint taken through the alias records the same tree as one taken directly, and
// an edit made through it is a modification. Before the walk entered an aliased anchor,
// each of these read every file as deleted.
func TestProjectReachedThroughAnAliasObservesTheRealTree(t *testing.T) {
	root := initProject(t)
	write(t, root, "a.txt", "a\n")
	write(t, root, "src/b.txt", "b\n")
	baseline := checkpointID(t, root)

	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(root, alias); err != nil {
		if os.Getenv("AWA_REQUIRE_SYMLINK_TESTS") != "" {
			t.Fatalf("AWA_REQUIRE_SYMLINK_TESTS is set, but this platform will not create a symlink: %v", err)
		}
		t.Skipf("this platform will not create a symlink: %v", err)
	}
	elsewhere := t.TempDir()

	for _, inv := range []struct {
		name string
		dir  string
		root []string
	}{
		{"alias as working directory", alias, nil},
		{"alias as --root", elsewhere, []string{"--root", alias}},
	} {
		t.Run(inv.name, func(t *testing.T) {
			with := func(args ...string) []string { return append(args, inv.root...) }

			code, stdout, stderr := awa(t, inv.dir, with("changes")...)
			if code != 0 || !strings.Contains(stdout, "no changes") {
				t.Fatalf("changes through the alias: exit=%d stdout=%q stderr=%q, want no changes", code, stdout, stderr)
			}

			code, stdout, stderr = awa(t, inv.dir, with("checkpoint", "--json", "-m", inv.name)...)
			if code != 0 {
				t.Fatalf("checkpoint through the alias: exit=%d stderr=%q", code, stderr)
			}
			var env struct {
				Data struct {
					ID string `json:"id"`
				} `json:"data"`
			}
			if err := json.Unmarshal([]byte(stdout), &env); err != nil || env.Data.ID == "" {
				t.Fatalf("checkpoint --json through the alias: %v\n%s", err, stdout)
			}
			code, stdout, stderr = awa(t, inv.dir, with("changes", baseline+".."+env.Data.ID)...)
			if code != 0 || !strings.Contains(stdout, "no changes") {
				t.Fatalf("baseline..alias checkpoint: exit=%d stdout=%q stderr=%q, want the same tree", code, stdout, stderr)
			}
		})
	}

	write(t, alias, "src/b.txt", "b2\n")
	code, stdout, stderr := awa(t, alias, "changes")
	if code != 0 || !strings.Contains(stdout, "M src/b.txt") || strings.Contains(stdout, "D ") {
		t.Fatalf("an edit through the alias: exit=%d stdout=%q stderr=%q, want a modification and no deletion", code, stdout, stderr)
	}
}
