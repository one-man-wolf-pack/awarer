package fsx

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// TestExclusivePublicationPreservesTheFirstBytes is the native witness for the
// exclusive publishers: a second publication at an occupied name fails with
// os.ErrExist and leaves the first committed bytes in place. The repeat payload is
// fully produced (the stream callback must have run) before the collision, so only a
// link-if-absent can pass — an overwrite or rename would replace the bytes, and a
// pre-check would never reach the write. It runs on every platform, with or without a
// directory sync, and the replacement path is checked alongside so the two stay
// distinct.
func TestExclusivePublicationPreservesTheFirstBytes(t *testing.T) {
	first, second := []byte("first committed bytes"), []byte("a repeat that must not land")
	const perm = 0o600

	stream := func(data []byte, ran *bool) func(io.Writer) error {
		return func(w io.Writer) error {
			*ran = true
			_, err := w.Write(data)
			return err
		}
	}
	forms := []struct {
		name    string
		stage   string // directory a publisher's temp lives in, if not the destination
		publish func(root string, data []byte, ran *bool) error
	}{
		{name: "PublishBytesNoFollow", publish: func(root string, data []byte, ran *bool) error {
			*ran = true
			return PublishBytesNoFollow(root, "d", "f", data, perm)
		}},
		{name: "PublishBytesAt", publish: func(root string, data []byte, ran *bool) error {
			dir, err := MkdirAllNoFollow(root, "d", 0o700)
			if err != nil {
				return err
			}
			defer func() { _ = dir.Close() }()
			*ran = true
			return PublishBytesAt(dir, "f", data, perm)
		}},
		{name: "PublishStreamNoFollow", publish: func(root string, data []byte, ran *bool) error {
			return PublishStreamNoFollow(root, "d", "f", perm, stream(data, ran))
		}},
		{name: "PublishStreamStagedNoFollow", stage: "stage", publish: func(root string, data []byte, ran *bool) error {
			return PublishStreamStagedNoFollow(root, "stage", "d", "f", perm, stream(data, ran))
		}},
	}
	for _, tc := range forms {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			var ran bool
			if err := tc.publish(root, first, &ran); err != nil {
				t.Fatalf("first publication: %v", err)
			}
			ran = false
			err := tc.publish(root, second, &ran)
			if !errors.Is(err, os.ErrExist) {
				t.Fatalf("repeat publication err = %v, want os.ErrExist", err)
			}
			if !ran {
				t.Fatal("the repeat payload was never produced; the witness did not reach the link")
			}
			got, rerr := os.ReadFile(filepath.Join(root, "d", "f"))
			if rerr != nil {
				t.Fatal(rerr)
			}
			if !bytes.Equal(got, first) {
				t.Fatalf("published bytes = %q after a refused repeat, want the first %q", got, first)
			}
			for _, d := range []string{"d", tc.stage} {
				if d == "" {
					continue
				}
				requireNoPublishTemp(t, filepath.Join(root, d))
			}
		})
	}

	t.Run("ReplaceBytesNoFollow replaces", func(t *testing.T) {
		root := t.TempDir()
		if err := PublishBytesNoFollow(root, "d", "f", first, perm); err != nil {
			t.Fatal(err)
		}
		if err := ReplaceBytesNoFollow(root, "d", "f", second, perm); err != nil {
			t.Fatalf("ReplaceBytesNoFollow: %v", err)
		}
		got, err := os.ReadFile(filepath.Join(root, "d", "f"))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, second) {
			t.Fatalf("replaced bytes = %q, want %q", got, second)
		}
	})
}

func requireNoPublishTemp(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if IsPublishTempName(e.Name()) {
			t.Errorf("a refused publication left temp %s in %s", e.Name(), dir)
		}
	}
}
