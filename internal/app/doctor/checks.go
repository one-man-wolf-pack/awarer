package doctor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"

	"awarer/internal/domain/checkpoint"
	"awarer/internal/domain/doctor"
	"awarer/internal/domain/hashing"
	"awarer/internal/domain/paths"
	restoredom "awarer/internal/domain/restore"
	"awarer/internal/domain/runcache"
	"awarer/internal/domain/worktree"
	"awarer/internal/infra/blake3hash"
	"awarer/internal/infra/blobstore"
	"awarer/internal/infra/checkpointjson"
	"awarer/internal/infra/fsx"
	"awarer/internal/infra/gitmeta"
	"awarer/internal/infra/lockfile"
	"awarer/internal/infra/projfs"
	"awarer/internal/infra/restorestore"
	"awarer/internal/infra/runstore"
	"awarer/internal/infra/sqliteindex"
)

// checkLayout verifies the required .awa directory layout. The config itself was
// already parsed and validated upstream (a bad config exits before doctor's checks
// run), so it counts as one passed check here; each required directory is then
// checked for presence and for being a real directory. Doctor never creates a
// missing directory — it reports layout damage rather than silently normalizing it.
func (s *Service) checkLayout(layout paths.Layout, rep *report) {
	// Config reached this point already decoded and validated, so it is healthy.
	rep.pass()

	root := layout.Root()
	for _, d := range layout.RequiredDirs() {
		ok, err := projfs.DirExists(d)
		switch {
		case errors.Is(err, projfs.ErrNotDirectory):
			rep.add(finding(doctor.CodeRequiredDirNotDir, doctor.SeverityError, doctor.SubsystemLayout,
				d, filepath.Base(d), "required path exists but is not a directory", false))
		case err != nil:
			rep.add(finding(doctor.CodeRequiredDirMissing, doctor.SeverityError, doctor.SubsystemLayout,
				d, filepath.Base(d), "cannot check required directory: "+err.Error(), false))
		case !ok:
			rep.add(finding(doctor.CodeRequiredDirMissing, doctor.SeverityError, doctor.SubsystemLayout,
				d, filepath.Base(d), "required directory is missing", false))
		default:
			// DirExists stats through symlinks, so a required storage dir replaced by a
			// symlink (even one pointing at a real directory, or at a path outside the
			// project) passes the check above. Confirm the directory is reachable without
			// following any symlinked component, the same no-follow policy the store
			// adapters enforce, so a symlinked .awa path is reported rather than trusted.
			if perr := requireRealDir(root, d); perr != nil {
				rep.add(finding(doctor.CodeRequiredDirNotDir, doctor.SeverityError, doctor.SubsystemLayout,
					d, filepath.Base(d), "required directory is not reachable without following a symlink: "+perr.Error(), false))
			} else {
				rep.pass()
			}
		}
	}
}

// requireRealDir confirms dir is a real directory reached from root without
// following a symlinked component. It is the no-follow counterpart to a stat-based
// check: a symlinked ancestor or leaf surfaces as an error rather than being
// silently traversed.
func requireRealDir(root, dir string) error {
	rel, err := fsx.RelUnder(root, dir)
	if err != nil {
		return err
	}
	f, err := fsx.OpenDirNoFollow(root, rel)
	if err != nil {
		return err
	}
	return f.Close()
}

// checkCheckpoints validates every committed checkpoint's header, streams its manifest
// (never materializing it), and verifies that each regular blob-stored entry's blob
// is present — and, in strict mode, that it still hashes to its address. Hash-only
// entries carry no blob and are not flagged; skipped records are valid diagnostics.
// A corrupt header or manifest is reported through the checkpoint repository's own
// validation, not a more forgiving re-parse.
func (s *Service) checkCheckpoints(ctx context.Context, layout paths.Layout, strict bool, rep *report) {
	repo := checkpointjson.NewRepo(layout)
	ids, err := repo.ListIDs(ctx)
	if err != nil {
		rep.add(finding(doctor.CodeCheckpointCorrupt, doctor.SeverityError, doctor.SubsystemCheckpoints,
			layout.CheckpointsDir(), "checkpoints", "checkpoint store is structurally corrupt: "+err.Error(), false))
		return
	}

	// One verifier serves the whole walk: blob content is immutable and addressed by
	// hash, so a hash this walk has already fully verified needs no second read no
	// matter how many checkpoints reference it. Histories reference the same content
	// tens of times over, and the verifier is discarded when this walk returns.
	verifier := newCheckpointBlobVerifier(layout, strict)

	for _, id := range ids {
		// Honor cancellation mid-walk: a large local history is interruptible rather than
		// checked to completion. Run re-reads ctx.Err after this check and surfaces it.
		if ctx.Err() != nil {
			return
		}
		s.checkOneCheckpoint(ctx, layout, repo, id, verifier, rep)
	}
	s.checkHeaderless(ctx, layout, repo, rep)
}

func (s *Service) checkHeaderless(ctx context.Context, layout paths.Layout, repo *checkpointjson.Repo, rep *report) {
	err := repo.EachHeaderless(ctx, func(rem checkpointjson.Remnant) error {
		rep.add(remnantFinding(rem))
		return nil
	})
	if err != nil && ctx.Err() == nil {
		rep.add(finding(doctor.CodeIncompleteUninspected, doctor.SeverityWarning, doctor.SubsystemCheckpoints,
			layout.CheckpointsDir(), "checkpoints", "checkpoint directories without a header could not be enumerated: "+err.Error(), false))
	}
}

// The wording stays short of "corrupt" or "abandoned" because a publisher that has not
// reached its header yet looks identical; only repair, under writer exclusion, decides.
func remnantFinding(rem checkpointjson.Remnant) doctor.Finding {
	subject := rem.ID.String()
	switch rem.State {
	case checkpointjson.RemnantEligible:
		return finding(doctor.CodeIncompletePublication, doctor.SeverityWarning, doctor.SubsystemCheckpoints,
			rem.Path, subject, "checkpoint directory has no header (publication incomplete or still in progress); doctor --repair removes its publication files", true)
	case checkpointjson.RemnantUnsupported:
		return finding(doctor.CodeIncompletePublication, doctor.SeverityWarning, doctor.SubsystemCheckpoints,
			rem.Path, subject, "checkpoint directory has no header and "+rem.Detail+"; doctor --repair leaves it in place", false)
	default:
		return finding(doctor.CodeIncompleteUninspected, doctor.SeverityWarning, doctor.SubsystemCheckpoints,
			rem.Path, subject, "checkpoint directory without a readable header could not be inspected: "+rem.Detail, false)
	}
}

func (s *Service) checkOneCheckpoint(ctx context.Context, layout paths.Layout, repo *checkpointjson.Repo, id checkpoint.CheckpointID, verifier *checkpointBlobVerifier, rep *report) {
	checkpointPath := filepath.Join(layout.CheckpointsDir(), id.String())

	// An unreadable header is the finding; a readable one is what the manifest below is
	// verified against.
	h, err := repo.Header(id)
	if err != nil {
		// An incompatible schema is intact evidence this build has no reader for, not
		// damage: report it distinctly (a stable code the user can act on) rather than as
		// mysterious corruption. It is not repairable — awa does not migrate, decode, or
		// quarantine such a record; the answer is a binary that reads it, not deletion.
		if errors.Is(err, checkpoint.ErrIncompatibleFormat) {
			rep.add(finding(doctor.CodeCheckpointIncompatibleFormat, doctor.SeverityError, doctor.SubsystemCheckpoints,
				checkpointPath, id.Short(), err.Error()+"; "+paths.IncompatibleEvidenceHint(), false))
			return
		}
		rep.add(finding(doctor.CodeCheckpointCorrupt, doctor.SeverityError, doctor.SubsystemCheckpoints,
			checkpointPath, id.Short(), "checkpoint header is corrupt: "+err.Error(), false))
		return
	}

	stream, err := repo.OpenManifest(id)
	if err != nil {
		code, msg := classifyManifestErr(err)
		rep.add(finding(code, doctor.SeverityError, doctor.SubsystemCheckpoints, checkpointPath, id.Short(), msg, false))
		return
	}
	raw, err := stream.Open(ctx)
	if err != nil {
		code, msg := classifyManifestErr(err)
		rep.add(finding(code, doctor.SeverityError, doctor.SubsystemCheckpoints, checkpointPath, id.Short(), msg, false))
		return
	}
	cur, err := checkpoint.VerifiedManifest(h, verifier.hasher, raw)
	if err != nil {
		code, msg := classifyManifestErr(err)
		rep.add(finding(code, doctor.SeverityError, doctor.SubsystemCheckpoints, checkpointPath, id.Short(), msg, false))
		return
	}
	defer func() { _ = cur.Close() }()

	// Blob findings come from entries the manifest has not yet been verified to hold:
	// a substituted digest would otherwise surface as a missing blob and hide the
	// manifest damage. They are held until the drain verifies, and dropped if it does not.
	var blobFindings report
	for cur.Next() {
		rec := cur.Record()
		e, ok := rec.Entry()
		if !ok {
			continue // skipped records are valid diagnostics, not corruption
		}
		if e.Kind != worktree.KindRegular || e.Storage != worktree.StorageBlob {
			continue // directories, symlinks, and hash-only entries carry no blob
		}
		verifier.verify(e, checkpointPath, &blobFindings)
	}
	if err := cur.Err(); err != nil {
		code, msg := classifyManifestErr(err)
		rep.add(finding(code, doctor.SeverityError, doctor.SubsystemCheckpoints, checkpointPath, id.Short(), msg, false))
		return
	}
	before := len(rep.findings)
	rep.findings = append(rep.findings, blobFindings.findings...)
	if err := drainCoverage(ctx, repo.Coverage, id); err != nil {
		rep.add(finding(doctor.CodeCheckpointFrontierCorrupt, doctor.SeverityError, doctor.SubsystemCheckpoints,
			checkpointPath, id.Short(), "checkpoint exclusion frontier is corrupt: "+err.Error(), false))
		return
	}

	if len(rep.findings) == before {
		rep.pass()
	}
}

func drainCoverage[ID any](ctx context.Context, open func(ID) (worktree.Coverage, error), id ID) error {
	coverage, err := open(id)
	if err != nil {
		return err
	}
	stream, _, ok := coverage.Frontier()
	if !ok {
		return nil
	}
	cur, err := stream.Open(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = cur.Close() }()
	for cur.Next() {
	}
	return cur.Err()
}

// checkpointBlobVerifier verifies the blobs referenced by one checkpoint walk. It owns
// the store and hasher for that walk and remembers which content hashes it has already
// verified in full, so content referenced by many checkpoints is read once.
//
// Only success is remembered. A failure is deliberately re-checked at every reference:
// that keeps one actionable finding per damaged location, and stops a transient read
// error from becoming an invocation-wide verdict. The set therefore grows with unique
// verified content, never with references, and holds no path, entry, or blob bytes.
//
// A blob replaced or removed by an outside actor after this walk verified it is outside
// the cooperative single-process boundary; immutable content addressed by hash needs no
// re-reading ceremony for that race.
type checkpointBlobVerifier struct {
	blobs    *blobstore.FS
	hasher   hashing.Hasher
	strict   bool
	verified map[hashing.ContentHash]struct{}
}

func newCheckpointBlobVerifier(layout paths.Layout, strict bool) *checkpointBlobVerifier {
	// The hasher is required in every mode: checkOneCheckpoint verifies each manifest's
	// tree identity with it, and strict mode also recomputes blob digests.
	hasher := blake3hash.New()
	return &checkpointBlobVerifier{
		blobs:    blobstore.New(layout, hasher),
		hasher:   hasher,
		strict:   strict,
		verified: make(map[hashing.ContentHash]struct{}),
	}
}

// verify reports a missing or (in strict mode) corrupt blob referenced by a checkpoint
// entry. The entry is still read from its own checkpoint's manifest and still carries
// its own path and subject; only the blob read itself is skipped once the same hash has
// passed the check this mode selects.
func (v *checkpointBlobVerifier) verify(e worktree.Entry, checkpointPath string, rep *report) {
	if _, done := v.verified[e.Content]; done {
		return
	}
	if v.strict {
		v.verifyContent(e, checkpointPath, rep)
		return
	}
	v.verifyPresence(e, checkpointPath, rep)
}

// verifyPresence is the default check: the blob must be there, which costs no content
// read at all.
func (v *checkpointBlobVerifier) verifyPresence(e worktree.Entry, checkpointPath string, rep *report) {
	present, err := v.blobs.Has(e.Content)
	if err != nil {
		rep.add(finding(doctor.CodeCheckpointMissingBlob, doctor.SeverityError, doctor.SubsystemCheckpoints,
			checkpointPath, e.Path.String(), unreadableBlobMessage(e.Content, err), false))
		return
	}
	if !present {
		rep.add(finding(doctor.CodeCheckpointMissingBlob, doctor.SeverityError, doctor.SubsystemCheckpoints,
			checkpointPath, e.Path.String(), missingBlobMessage(e.Content), false))
		return
	}
	v.verified[e.Content] = struct{}{}
}

// missingBlobMessage and unreadableBlobMessage name the two ways access to a referenced
// blob fails. Both modes report through them: the default check learns absence from a
// false presence answer and strict mode from os.ErrNotExist out of the open that is
// that same probe, so neither the wording nor the store's own reason can drift apart
// between them.
func missingBlobMessage(h hashing.ContentHash) string {
	return "checkpoint entry references a missing blob " + h.String()
}

func unreadableBlobMessage(h hashing.ContentHash, err error) string {
	return "cannot read referenced blob " + h.String() + ": " + err.Error()
}

// verifyContent is the strict check: the blob is streamed through the walk's hasher and
// must still match its content address, catching bytes altered in place. The single
// open is the whole presence check too — it is the same root-anchored, no-follow,
// regular-file open the presence check performs, and it hands back the very descriptor
// the bytes are read from, so preceding it with a second traversal would prove nothing
// the open does not.
func (v *checkpointBlobVerifier) verifyContent(e worktree.Entry, checkpointPath string, rep *report) {
	rc, err := v.blobs.Open(e.Content)
	if err != nil {
		// This open is the presence probe, so it reports what the presence probe reports:
		// absence is the ordinary missing-blob damage, and anything else the store
		// refuses is the same unreadable blob the default check names.
		msg := unreadableBlobMessage(e.Content, err)
		if errors.Is(err, os.ErrNotExist) {
			msg = missingBlobMessage(e.Content)
		}
		rep.add(finding(doctor.CodeCheckpointMissingBlob, doctor.SeverityError, doctor.SubsystemCheckpoints,
			checkpointPath, e.Path.String(), msg, false))
		return
	}
	got, herr := v.hasher.HashReader(rc)
	_ = rc.Close()
	if herr != nil {
		rep.add(finding(doctor.CodeCheckpointMissingBlob, doctor.SeverityError, doctor.SubsystemCheckpoints,
			checkpointPath, e.Path.String(), "cannot rehash referenced blob "+e.Content.String()+": "+herr.Error(), false))
		return
	}
	if got != e.Content {
		rep.add(finding(doctor.CodeCheckpointMissingBlob, doctor.SeverityError, doctor.SubsystemCheckpoints,
			checkpointPath, e.Path.String(), "referenced blob is present but does not match its address "+e.Content.String(), false))
		return
	}
	v.verified[e.Content] = struct{}{}
}

// classifyManifestErr maps a checkpoint-store error to the most specific finding
// code. A manifest the header promised but that is gone is missing-manifest;
// anything else the store rejected (a malformed line, a truncated manifest, a bad
// record, a verification mismatch) is manifest-corrupt. A missing payload is also
// tagged as store corruption, so its identity is checked first.
func classifyManifestErr(err error) (doctor.FindingCode, string) {
	switch {
	case errors.Is(err, worktree.ErrManifestMissing):
		return doctor.CodeCheckpointMissingManifest, "checkpoint manifest is missing: " + err.Error()
	case errors.Is(err, checkpoint.ErrCorruptStore):
		return doctor.CodeCheckpointManifestCorrupt, "checkpoint manifest is corrupt: " + err.Error()
	default:
		return doctor.CodeCheckpointManifestCorrupt, "cannot read checkpoint manifest: " + err.Error()
	}
}

// checkRuns validates every run entry through the run store, which verifies its
// metadata, keys, and pointer invariants, and verifies each entry's stdout and
// stderr payloads by opening them (the store checks size and hash on open). Corrupt
// runs are reported, never deleted: corruption must stay visible, not be mistaken
// for an empty cache.
func (s *Service) checkRuns(ctx context.Context, layout paths.Layout, rep *report) {
	repo := runstore.New(layout, blake3hash.New())

	refs, err := repo.ListRefs(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return // cancelled mid-enumeration: Run surfaces ctx.Err, not a corruption finding
		}
		rep.add(finding(doctor.CodeRunCorrupt, doctor.SeverityError, doctor.SubsystemRuns,
			layout.RunsDir(), "runs", "run store is unreadable: "+err.Error(), false))
		return
	}

	for _, id := range refs {
		if ctx.Err() != nil {
			return // honor cancellation mid-walk; Run re-reads ctx.Err and surfaces it
		}
		runPath := repo.EntryPath(id)
		entry, err := repo.Get(id)
		if err != nil {
			switch {
			case errors.Is(err, runcache.ErrIncompatibleEntry):
				// A run entry declaring a metadata schema this build cannot read: intact, but
				// never reusable, so it is reported as incompatible — a distinct state — rather
				// than corruption. It is never served as a hit (lookup treats it as a miss) and
				// gc retains it; clear it with 'awa run rm' or by removing .awa/runs. The
				// store's error names the persisted and expected schema versions, so this
				// detail forwards it instead of restating a boundary that moves.
				rep.add(finding(doctor.CodeRunIncompatibleFormat, doctor.SeverityWarning, doctor.SubsystemRuns,
					runPath, id.Short(), "never reused: "+err.Error()+"; "+paths.IncompatibleEvidenceHint(), false))
			case errors.Is(err, runcache.ErrCorruptStore):
				rep.add(finding(doctor.CodeRunCorrupt, doctor.SeverityError, doctor.SubsystemRuns,
					runPath, id.Short(), "run entry is corrupt: "+err.Error(), false))
			case errors.Is(err, runcache.ErrNotFound):
				// Raced with a concurrent delete; not corruption.
			default:
				rep.add(finding(doctor.CodeRunCorrupt, doctor.SeverityError, doctor.SubsystemRuns,
					runPath, id.Short(), "cannot read run entry: "+err.Error(), false))
			}
			continue
		}
		if s.verifyRunPayloads(ctx, repo, entry, runPath, rep) {
			rep.pass()
		}
	}

	s.checkRunPointers(repo, layout, rep)
}

// checkRestores validates the restore recovery-observation store: the one record
// kind whose loss is irreversible, since it is the only evidence an applied restore
// can be undone from.
//
// Two conditions matter and are reported separately. A record that cannot be read
// is corruption — GC also fails its blob sweep closed on it, so naming it here is
// what tells a user which record to remove. A record that reads cleanly but whose
// captured content is no longer in the blob store is worse in a quieter way: the
// record still claims complete content, so it would resolve as a restore source and
// then refuse at apply time. Reporting it as a distinct code means the honest answer
// — "this undo is no longer available" — is visible before someone relies on it.
func (s *Service) checkRestores(ctx context.Context, layout paths.Layout, rep *report) {
	hasher := blake3hash.New()
	repo := restorestore.New(layout, hasher)
	blobs := blobstore.New(layout, hasher)

	findings, err := repo.List(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return // cancelled mid-enumeration: Run surfaces ctx.Err, not a corruption finding
		}
		rep.add(finding(doctor.CodeRestoreRecoveryCorrupt, doctor.SeverityError, doctor.SubsystemRestores,
			layout.RestoresDir(), "restores", "restore recovery store is unreadable: "+err.Error(), false))
		return
	}
	for _, f := range findings {
		if ctx.Err() != nil {
			return
		}
		subject := f.ID.Short()
		path := filepath.Join(layout.RestoresDir(), f.ID.String())
		if f.ID.IsZero() {
			subject, path = f.Name, filepath.Join(layout.RestoresDir(), f.Name)
		}
		if !f.Readable() {
			if errors.Is(f.Err, restoredom.ErrIncompatibleRecoveryRecord) {
				rep.add(finding(doctor.CodeRestoreRecoveryIncompatible, doctor.SeverityWarning, doctor.SubsystemRestores,
					path, subject, "retained but not readable by this build: "+f.Err.Error()+"; "+paths.IncompatibleEvidenceHint(), false))
				continue
			}
			rep.add(finding(doctor.CodeRestoreRecoveryCorrupt, doctor.SeverityError, doctor.SubsystemRestores,
				path, subject, "restore recovery observation is corrupt or unreadable: "+f.Err.Error(), false))
			continue
		}
		if s.verifyRecoveryPayloads(ctx, repo, blobs, f.ID, path, subject, rep) {
			rep.pass()
		}
	}
}

// verifyRecoveryPayloads drains one recovery observation's manifest and confirms the
// blob store still holds every byte it captured. It reports whether the record is
// intact.
func (s *Service) verifyRecoveryPayloads(ctx context.Context, repo *restorestore.Repo, blobs *blobstore.FS, id restoredom.OperationID, path, subject string, rep *report) bool {
	read, err := repo.Open(ctx, id)
	if err != nil {
		rep.add(finding(doctor.CodeRestoreRecoveryCorrupt, doctor.SeverityError, doctor.SubsystemRestores,
			path, subject, "restore recovery observation payloads are unreadable: "+err.Error(), false))
		return false
	}
	cur, err := read.Manifest().Open(ctx)
	if err != nil {
		rep.add(finding(doctor.CodeRestoreRecoveryCorrupt, doctor.SeverityError, doctor.SubsystemRestores,
			path, subject, "restore recovery manifest is unreadable: "+err.Error(), false))
		return false
	}
	defer func() { _ = cur.Close() }()
	intact := true
	for cur.Next() {
		if ctx.Err() != nil {
			return false
		}
		e, ok := cur.Record().Entry()
		if !ok || e.Kind != worktree.KindRegular || e.Storage != worktree.StorageBlob {
			continue
		}
		has, herr := blobs.Has(e.Content)
		if herr != nil {
			rep.add(finding(doctor.CodeRestoreRecoveryMissingBlob, doctor.SeverityError, doctor.SubsystemRestores,
				path, subject, "cannot verify captured content for "+e.Path.String()+": "+herr.Error(), false))
			intact = false
			continue
		}
		if !has {
			rep.add(finding(doctor.CodeRestoreRecoveryMissingBlob, doctor.SeverityError, doctor.SubsystemRestores,
				path, subject, "captured content for "+e.Path.String()+" is missing, so this restore can no longer be undone", false))
			intact = false
		}
	}
	if err := cur.Err(); err != nil {
		rep.add(finding(doctor.CodeRestoreRecoveryCorrupt, doctor.SeverityError, doctor.SubsystemRestores,
			path, subject, "restore recovery manifest is corrupt: "+err.Error(), false))
		return false
	}
	// The covered scope bounds what the record proves absent, so a record whose scope
	// payload is unreadable cannot drive a correct inverse restore either.
	scope, err := read.Scope().Open(ctx)
	if err != nil {
		rep.add(finding(doctor.CodeRestoreRecoveryCorrupt, doctor.SeverityError, doctor.SubsystemRestores,
			path, subject, "restore recovery covered scope is unreadable: "+err.Error(), false))
		return false
	}
	defer func() { _ = scope.Close() }()
	for scope.Next() { //nolint:revive // draining is the point: the count check runs at clean EOF
	}
	if err := scope.Err(); err != nil {
		rep.add(finding(doctor.CodeRestoreRecoveryCorrupt, doctor.SeverityError, doctor.SubsystemRestores,
			path, subject, "restore recovery covered scope is corrupt: "+err.Error(), false))
		return false
	}
	return intact
}

// checkRunPointers validates the run-cache key pointer store the same way Lookup
// does: a pointer that is undecodable, dangling, points to a run with a different
// key, or points to a non-reusable run would turn a real cache lookup into
// corruption, so it is reported as run-pointer-corrupt rather than left to surface
// only at run time.
func (s *Service) checkRunPointers(repo *runstore.Repo, layout paths.Layout, rep *report) {
	problems, err := repo.InspectKeyPointers()
	if err != nil {
		rep.add(finding(doctor.CodeRunPointerCorrupt, doctor.SeverityError, doctor.SubsystemRuns,
			layout.RunsDir(), "run key pointers", "run key pointer store is unreadable: "+err.Error(), false))
		return
	}
	if len(problems) == 0 {
		rep.pass()
		return
	}
	for _, p := range problems {
		rep.add(finding(doctor.CodeRunPointerCorrupt, doctor.SeverityError, doctor.SubsystemRuns,
			p.Path, filepath.Base(p.Path), p.Detail, false))
	}
}

// replayPayloadNote states the operator's choices for a stored output stream that
// fails verification. No repair covers it; if the run is the cached result a later
// `awa run` would replay, that run fails until the same invocation is repeated with
// --refresh, which executes afresh without repairing this record. Removing the record
// is a separate destructive choice. It is limited to the stdout/stderr payloads,
// the only ones a replay verifies.
func replayPayloadNote(id runcache.RunID) string {
	return "; doctor --repair cannot fix it. If awa run selects this cached result, it fails without running the wrapped command; " +
		"repeating that invocation with --refresh executes it afresh but does not repair this record. " +
		"Removing the record (awa run rm " + id.String() + ") is a separate destructive choice"
}

// verifyRunPayloads opens an entry's durable evidence through the store (which
// verifies size and hash on open): the stdout and stderr payloads and the pre/post
// observation manifests the entry claims to have. It reports any that fail to
// verify and returns true only when all of them are healthy.
func (s *Service) verifyRunPayloads(ctx context.Context, repo *runstore.Repo, entry runcache.RunEntry, runPath string, rep *report) bool {
	healthy := true
	if so, err := repo.OpenStdout(entry.ID); err != nil {
		rep.add(finding(doctor.CodeRunPayloadCorrupt, doctor.SeverityError, doctor.SubsystemRuns,
			runPath, entry.ID.Short(), "run stdout payload is corrupt: "+err.Error()+replayPayloadNote(entry.ID), false))
		healthy = false
	} else {
		_ = so.Close()
	}
	if se, err := repo.OpenStderr(entry.ID); err != nil {
		rep.add(finding(doctor.CodeRunPayloadCorrupt, doctor.SeverityError, doctor.SubsystemRuns,
			runPath, entry.ID.Short(), "run stderr payload is corrupt: "+err.Error()+replayPayloadNote(entry.ID), false))
		healthy = false
	} else {
		_ = se.Close()
	}
	// A recorded run's pre/post observation manifests are durable evidence too. Every
	// decoded entry carries its before-observation, so that manifest is always verified;
	// the after is verified when the entry has one, since a post-scan-failed run is
	// legitimately without it and must not be flagged for the absence.
	if err := drainRunManifest(ctx, repo.OpenBeforeManifest, entry.ID); err != nil {
		rep.add(finding(doctor.CodeRunPayloadCorrupt, doctor.SeverityError, doctor.SubsystemRuns,
			runPath, entry.ID.Short(), "run before-observation manifest is corrupt: "+err.Error(), false))
		healthy = false
	}
	if entry.After != nil {
		if err := drainRunManifest(ctx, repo.OpenAfterManifest, entry.ID); err != nil {
			rep.add(finding(doctor.CodeRunPayloadCorrupt, doctor.SeverityError, doctor.SubsystemRuns,
				runPath, entry.ID.Short(), "run after-observation manifest is corrupt: "+err.Error(), false))
			healthy = false
		}
	}
	for _, obs := range []struct {
		label string
		after bool
	}{{"before", false}, {"after", true}} {
		if obs.after && entry.After == nil {
			continue
		}
		open := func(id runcache.RunID) (worktree.Coverage, error) {
			read, err := repo.Observation(id, obs.after)
			return read.Coverage(), err
		}
		if err := drainCoverage(ctx, open, entry.ID); err != nil {
			rep.add(finding(doctor.CodeRunPayloadCorrupt, doctor.SeverityError, doctor.SubsystemRuns,
				runPath, entry.ID.Short(), "run "+obs.label+"-observation exclusion frontier is corrupt: "+err.Error(), false))
			healthy = false
		}
	}
	return healthy
}

// drainRunManifest opens and fully reads one of a run's observation manifests
// through the verifying stream, so a missing, truncated, or tampered manifest
// surfaces as an error rather than passing silently.
func drainRunManifest(ctx context.Context, open func(runcache.RunID) (worktree.ManifestStream, error), id runcache.RunID) error {
	stream, err := open(id)
	if err != nil {
		return err
	}
	cur, err := stream.Open(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = cur.Close() }()
	for cur.Next() {
	}
	return cur.Err()
}

// checkIndex inspects the derived worktree index without modifying it and maps the
// inspector's outcome to a finding: a missing or current index is healthy (built
// lazily); a newer-than-supported schema is a non-repairable error (rebuilding would
// downgrade a newer awa's state); a stale or corrupt schema is a repairable error
// (acceleration-only state the next scan recreates); and an index that could not be
// accessed (busy, locked, or permission) is a non-repairable warning, because doctor
// must not delete an index it merely could not read.
func (s *Service) checkIndex(layout paths.Layout, strict bool, rep *report) {
	err := sqliteindex.Inspect(layout.IndexesDir(), strict)
	indexPath := filepath.Join(layout.IndexesDir(), sqliteindex.FileName)
	switch {
	case err == nil:
		rep.pass()
	case errors.Is(err, sqliteindex.ErrSchemaTooNew):
		// A newer schema cannot be safely rebuilt: that would downgrade state a newer
		// awa owns, so it is reported but not offered for repair.
		rep.add(finding(doctor.CodeIndexSchemaInvalid, doctor.SeverityError, doctor.SubsystemIndex,
			indexPath, "worktree index", err.Error(), false))
	case errors.Is(err, sqliteindex.ErrSchemaStale):
		// An older or structurally-mismatched schema is derived state the next scan
		// recreates, so it is repairable by rebuild.
		rep.add(finding(doctor.CodeIndexStale, doctor.SeverityError, doctor.SubsystemIndex,
			indexPath, "worktree index", "worktree index schema is out of date and can be rebuilt", true))
	case errors.Is(err, sqliteindex.ErrCorrupt):
		// A malformed database is accessible but unusable derived state: safe to discard
		// and rebuild.
		rep.add(finding(doctor.CodeIndexUnreadable, doctor.SeverityError, doctor.SubsystemIndex,
			indexPath, "worktree index", "worktree index is corrupt: "+err.Error(), true))
	case errors.Is(err, sqliteindex.ErrUnavailable):
		// Busy/locked (an active writer), a permission problem, or an I/O failure is not
		// a content judgment: doctor must not delete an index it merely could not read,
		// so this is a non-repairable warning rather than a corruption error.
		rep.add(finding(doctor.CodeIndexUnreadable, doctor.SeverityWarning, doctor.SubsystemIndex,
			indexPath, "worktree index", "worktree index could not be read (busy, locked, or permission); not verified: "+err.Error(), false))
	default:
		// An unexpected internal failure (e.g. computing the expected schema): report it
		// without offering a destructive repair.
		rep.add(finding(doctor.CodeIndexUnreadable, doctor.SeverityError, doctor.SubsystemIndex,
			indexPath, "worktree index", "worktree index could not be verified: "+err.Error(), false))
	}
}

// checkTemp inspects only the known temp locations and reports each artifact
// found there: one older than the stale threshold is a crash leftover and a
// repairable orphan, while a fresh one may belong to an active operation and is a
// non-repairable warning doctor must not delete. A published state directory is
// never a temp directory, so doctor does not touch checkpoints/, runs/, or
// store/blobs/ here.
func (s *Service) checkTemp(layout paths.Layout, rep *report) {
	// store/tmp is a required dir, so its integrity as a real directory is validated
	// no-follow by checkLayout; runs/tmp and the lock token staging dir are created on
	// demand and are not required, so the temp checker owns reporting when one exists
	// but is not a usable directory.
	tempDirs := []struct {
		path     string
		required bool
	}{
		{layout.TmpDir(), true},                         // store/tmp
		{filepath.Join(layout.RunsDir(), "tmp"), false}, // runs/tmp
		{lockfile.StagingDir(layout.LocksDir()), false}, // locks/staging
	}
	for _, td := range tempDirs {
		s.checkOneTempDir(layout.Root(), td.path, td.required, rep)
	}
}

func (s *Service) checkOneTempDir(root, dir string, required bool, rep *report) {
	relDir, err := fsx.RelUnder(root, dir)
	if err != nil {
		return
	}
	entries, err := fsx.ReadDirNoFollow(root, relDir)
	if err != nil {
		switch {
		case errors.Is(err, os.ErrNotExist):
			rep.pass() // an absent temp dir is a clean temp dir
		case required:
			// store/tmp's integrity as a real directory is checkLayout's no-follow
			// required-dir check; returning avoids double-reporting the same damage.
		default:
			// A non-required temp dir (runs/tmp) that exists but cannot be read no-follow
			// — a symlink, a file, or an unreadable node — is temp corruption no other
			// check covers, so report it here.
			rep.add(finding(doctor.CodeTempUnreadable, doctor.SeverityError, doctor.SubsystemTemp,
				dir, filepath.Base(dir), "temp directory is not a readable directory: "+err.Error(), false))
		}
		return
	}
	if len(entries) == 0 {
		rep.pass()
		return
	}
	now := s.now()
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		// A temp artifact is only safely removable once it is provably not an active
		// operation: blob materialize and run capture stage their work in these same
		// dirs. Use age as that proof — an artifact older than the stale threshold is a
		// leftover from a crashed operation and is repairable; a fresh one may belong to
		// a writer running right now, so it is reported as a non-repairable warning that
		// --repair must not delete. An unreadable mtime is treated as fresh (the safe,
		// non-destructive default).
		info, err := e.Info()
		stale := err == nil && now.Sub(info.ModTime()) > s.staleAfter
		if stale {
			rep.add(finding(doctor.CodeOrphanTemp, doctor.SeverityWarning, doctor.SubsystemTemp,
				p, e.Name(), "orphan temp artifact (older than the stale threshold)", true))
		} else {
			rep.add(finding(doctor.CodeOrphanTemp, doctor.SeverityWarning, doctor.SubsystemTemp,
				p, e.Name(), "temp artifact present but too recent to remove safely (may be an active operation)", false))
		}
	}
}

// checkLocks inspects .awa/locks through the shared lock scanner. A file whose
// schema doctor recognizes is classified as active or stale; a stale recognized
// lock is repairable. A file the scanner does not recognize is an unknown lock — a
// warning, never a repair target, because deleting an unparsed lock could discard a
// live writer's protection.
func (s *Service) checkLocks(layout paths.Layout, rep *report) {
	entries, err := lockfile.ScanDir(layout.Root(), layout.LocksDir(), s.now(), s.staleAfter, s.hostname, s.processAlive)
	if err != nil {
		// As with temp dirs, a symlinked or unreadable locks dir is the required-dir
		// integrity of .awa/locks, which checkLayout validates and reports no-follow.
		return
	}
	if len(entries) == 0 {
		rep.pass()
		return
	}
	for _, e := range entries {
		if lockfile.IsExclusiveLockName(e.Name) {
			// An exclusive lock (gc.lock, restore.lock) is never removed by path. Under the
			// flock backend the file deliberately outlives its holder — releasing means
			// closing the descriptor, because unlinking would break flock for anyone
			// waiting — so a leftover file is normal rather than stale state. Under the
			// file-token fallback a stale token is reclaimed only by acquiring its name,
			// which checks ownership again; unlinking it after this unlocked diagnosis
			// could delete the token a later holder — the repair pass itself, for gc.lock —
			// has published since. What is worth reporting is platform-specific, so defer
			// to the lockfile package.
			switch lockfile.ExclusiveLockReportState(e) {
			case lockfile.EntryUnknown:
				rep.add(finding(doctor.CodeLockUnknown, doctor.SeverityWarning, doctor.SubsystemLocks,
					e.Path, e.Name, e.Detail, false))
			case lockfile.EntryStale:
				rep.add(staleExclusiveFinding(e))
			default:
				rep.pass()
			}
			continue
		}
		switch e.State {
		case lockfile.EntryUnknown:
			rep.add(finding(doctor.CodeLockUnknown, doctor.SeverityWarning, doctor.SubsystemLocks,
				e.Path, e.Name, e.Detail, false))
		case lockfile.EntryStale:
			rep.add(finding(doctor.CodeLockStale, doctor.SeverityWarning, doctor.SubsystemLocks,
				e.Path, e.Name, "stale lock (owner "+e.Record.Hostname+" pid is gone or record is past the stale threshold)", true))
		default:
			rep.pass() // an active lock is healthy
		}
	}
}

// staleExclusiveFinding reports a stale file-token exclusive lock with the recovery
// that actually reclaims it. doctor --repair takes the collector lock before repairing,
// and that acquisition reclaims a stale gc.lock, so the finding is repairable; the
// repair pass removes nothing by path for it. A stale restore.lock is reclaimed by the
// next restore --apply, which doctor does not run, so it is reported without a repair.
func staleExclusiveFinding(e lockfile.ScanEntry) doctor.Finding {
	owner := "stale lock (owner " + e.Record.Operation + " pid " + strconv.Itoa(e.Record.PID) + " on " + e.Record.Hostname +
		" is gone or the record is past the stale threshold)"
	if e.Name == lockfile.CollectorLockName {
		return finding(doctor.CodeLockStale, doctor.SeverityWarning, doctor.SubsystemLocks, e.Path, e.Name,
			owner+"; awa doctor --repair or the next awa gc reclaims it by taking the lock", true)
	}
	return finding(doctor.CodeLockStale, doctor.SeverityWarning, doctor.SubsystemLocks, e.Path, e.Name,
		owner+"; the next awa restore --apply reclaims it by taking the lock", false)
}

// checkGit warns when .awa is tracked by git. The git tracker is best-effort: an
// absent git, a non-git project, or a transient git failure yields no finding,
// because git's absence is normal and must never read as a project problem.
func (s *Service) checkGit(ctx context.Context, layout paths.Layout, rep *report) {
	tracker := s.git
	if tracker == nil {
		tracker = gitmeta.New(layout.Root())
	}
	tr, err := tracker.AwaTracking(ctx)
	if err != nil {
		// gitmeta already treats an absent git binary and a non-git project as a clean
		// (no error) result, so a non-nil error here is a genuine git failure. It is
		// reported as a warning — doctor could not determine git tracking — not as
		// silence that hides an unrun check behind a clean report.
		rep.add(finding(doctor.CodeGitCheckFailed, doctor.SeverityWarning, doctor.SubsystemGit,
			layout.AwaDir(), ".awa", "could not check whether .awa is tracked by git: "+err.Error(), false))
		return
	}
	if !tr.InRepo {
		return // not a git project: nothing to check
	}
	if tr.AwaTracked {
		rep.add(finding(doctor.CodeAwaTrackedByGit, doctor.SeverityWarning, doctor.SubsystemGit,
			layout.AwaDir(), ".awa", ".awa appears tracked by git; it is local cache, not source", false))
		return
	}
	rep.pass()
}

// checkStateGitignore verifies the awa-owned .awa/.gitignore guard that keeps the
// state directory out of git. It is deliberately git-independent — it inspects only
// the file's presence and content — so the guard is validated (and, with --repair,
// restored) even outside a git worktree. A missing or ineffective guard is a
// repairable warning; an unreadable guard is a non-repairable warning, since doctor
// could not classify it and must not overwrite what it could not read.
func (s *Service) checkStateGitignore(layout paths.Layout, rep *report) {
	state, err := projfs.InspectStateGitignore(layout)
	if err != nil {
		// The guard exists but could not be read (permission, I/O, or it is not a
		// regular file). Like an index doctor merely could not read, this is a
		// non-repairable warning: doctor must not overwrite a guard it could not
		// classify, and it is not the "missing" case.
		rep.add(finding(doctor.CodeStateGitignoreUnreadable, doctor.SeverityWarning, doctor.SubsystemGit,
			layout.StateGitignore(), ".awa/.gitignore", "could not read .awa/.gitignore guard: "+err.Error(), false))
		return
	}
	switch state {
	case projfs.StateGitignoreOK:
		rep.pass()
	case projfs.StateGitignoreMissing:
		rep.add(finding(doctor.CodeStateGitignoreMissing, doctor.SeverityWarning, doctor.SubsystemGit,
			layout.StateGitignore(), ".awa/.gitignore", ".awa/.gitignore guard is missing; .awa is not protected from git", true))
	default: // projfs.StateGitignoreIneffective
		rep.add(finding(doctor.CodeStateGitignoreIneffective, doctor.SeverityWarning, doctor.SubsystemGit,
			layout.StateGitignore(), ".awa/.gitignore", ".awa/.gitignore guard does not ignore .awa contents", true))
	}
}
