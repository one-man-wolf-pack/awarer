package lockfile

import (
	"io"
	"path/filepath"

	"awarer/internal/infra/fsx"
)

// StagingDirName is the subdirectory of the locks directory where lock tokens are
// prepared before publication. The scanner recognizes it only as a real directory of
// exactly this name; a file, symbolic link or anything else so named is read like any
// other entry and fails closed as an unknown lock. Its contents are unpublished
// temporary files, never protection: they follow the ordinary temp-artifact lifecycle
// (a fresh one may belong to a publisher in progress, an old one is an orphan).
const StagingDirName = "staging"

// StagingDir returns the token staging directory of locksDir.
func StagingDir(locksDir string) string { return filepath.Join(locksDir, StagingDirName) }

// publishToken installs data as the lock token name in locksDir, failing with an
// os.ErrExist-wrapped error if name already exists. Every other entry of the locks
// directory is read as protection, so the bytes are never written beside the tokens:
// they are staged in the lock-local staging directory, on the same filesystem as the
// tokens, and only the complete, synced record is hard-linked into place. A scanner
// therefore sees either no token or a whole one, never a publisher's empty or
// half-written file as an unknown lock. Staging is not protection — a writer is
// protected only once the installed token has passed the collector check — and a
// staged file lost before the link fails the publication rather than publishing
// anything else. Presence tokens and the file-token exclusive lock both publish here;
// the flock-backed exclusive lock writes its advisory record in place under its kernel
// lock and does not.
func publishToken(root, locksDir, name string, data []byte) error {
	relDir, err := fsx.RelUnder(root, locksDir)
	if err != nil {
		return err
	}
	stageRel, err := fsx.RelUnder(root, StagingDir(locksDir))
	if err != nil {
		return err
	}
	return fsx.PublishStreamStagedNoFollow(root, stageRel, relDir, name, presencePerm, func(w io.Writer) error {
		return writeStaged(w, data)
	})
}

// writeStaged writes a token's bytes into its staged file. It is a variable so a test
// can hold a real publication while its staged file is empty or partial.
var writeStaged = func(w io.Writer, data []byte) error {
	_, err := w.Write(data)
	return err
}
