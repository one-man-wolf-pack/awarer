# awa platform and filesystem support

awa is a local, single-user tool. Its correctness assumptions are those of a
local filesystem; behavior elsewhere is best-effort unless stated otherwise.

## Platforms

A release publishes six targets, and they do not all carry the same
evidence. The distinction is deliberate: "we build it" and "we run it" are
different claims, and the two do not line up the way the target list suggests.

```text
linux/amd64      Linux — the CI runtime platform: the whole test suite and race
                 detector on every change, plus the stress suite on each push to
                 the default branch
darwin/arm64     macOS — the development platform, exercised interactively every
                 day, but not covered by CI
windows/amd64    Windows — the whole ordinary test suite at runtime in CI on
                 every change, with symbolic-link capability required rather
                 than skipped; no race detector or stress suite there
freebsd/amd64    FreeBSD — compile-only, plus a focused CI runtime suite in a
                 FreeBSD 15.1 (x86_64) virtual machine on each push to the
                 default branch, covering the filesystem primitives, the private
                 local state and stores built on them, the collector lock, the
                 scanner, the worktree mutation restore writes through (symbolic
                 links required, not skipped), doctor, and the documentation
                 export; that run must be green before the release is authorized
darwin/amd64     compile-only
linux/arm64      compile-only
```

Compile-only means the binary is built for that platform in CI but is not
exercised at runtime there, so its behavior is best-effort. Treat a failure on
any published target as a bug worth reporting, not as an unsupported
configuration.

The two macOS archives require macOS 13 Ventura or later: Go 1.27 builds them,
and that is the oldest macOS its runtime supports. The Homebrew formula is a
source build compiled by Homebrew's own Go dependency, so it follows the macOS
versions Homebrew supports rather than a version this project pins.

Windows and FreeBSD both carry a runtime suite, but they do not carry the
same local-filesystem guarantees. FreeBSD runs the same native implementations as
Linux and macOS: descriptor-relative no-follow operations, so an operation reaches
its target through the directory it opened and a path swapped underneath it cannot
redirect the write; a kernel `flock` for the collector lock, so a crashed holder
releases it without anything to detect or steal; and complete change-time, device,
inode, and link-count fields in a scan signature. Windows exposes none of those,
and its lane proves the weaker behavior it actually runs — the final path component
is checked before the open rather than as part of it, an already-open directory is
re-resolved by name, the exclusive lock is a best-effort file-content protocol, and
those four stat fields are recorded as unavailable rather than guessed. Passing the
suite qualifies the ordinary workflows on Windows; it does not upgrade those weaker
guarantees to the Unix ones.

Because no kernel lock releases a Windows lock token, awa asks Windows whether the
process recorded in a token from this computer still exists. A process Windows
reports as nonexistent or terminated, whatever its exit code, makes its token stale
at once: writers and collectors stop waiting for it, the next `awa gc` or
`awa doctor --repair` reclaims a dead collector's token by taking the lock, and
`awa doctor` reports what is left. That check proves only absence. A process awa
may not query (access denied), a failed query, and a running process that has
reused the recorded process id all keep the token protected — awa cannot tell a
reused id from the original owner — and a token from another computer still goes
stale only after 24 hours. This makes crashed owners recoverable; it does not make
the token protocol a kernel lock.

On Windows the test suite needs the create-symbolic-link privilege (developer mode
or an elevated process) so that its link cases run instead of being skipped; awa
itself needs it only to restore a recorded symbolic link. Doctor does not inspect
Windows ACLs: its permission check reports `windows-acl-unassessed`, which is a
stated limit rather than a pass (see [awa help doctor](doctor.md)).

Two consequences worth naming, because the ordering above is not the intuitive
one: macOS is the most-used platform but the least automatically verified, and
Linux is the most verified even though it is not the one this project is
developed on.

## Filesystem assumptions

- awa relies on local-filesystem semantics: flock advisory locks, atomic rename
  and hard-link publication, and owner-private permissions. On Windows those
  permissions are whatever the `.awa/` ACLs grant; awa neither sets nor checks
  them.
- Network filesystems (NFS, SMB) are best-effort. Their locking and
  atomic-rename guarantees can differ, so concurrent use across hosts is not
  supported.

## Paths, case, and links

- paths in manifests and JSON are stored relative to the project root with `/`
  separators, on every platform.
- on darwin, Linux, and FreeBSD a backslash is an ordinary filename character, not
  a separator or an escape: a file such as `back\slash.txt` is scanned, recorded,
  compared, keyed as a run input, and restored under exactly that name, and it is
  never confused with `back/slash.txt`. Releases before this correction refused to
  read such a name: a checkpoint failed with `fsx: rel must be a clean
  slash-separated path within root`, `changes` listed it as `skipped:
  read-error`, and a run over it was stored `not-reusable(skipped-inputs)`.
  Nothing recorded before needs changing. Recording such a
  name does not make it portable: on Windows a backslash is the separator. A
  record read there keeps the name exactly as recorded, and a restore whose
  selection, `--all` included, depends on it is refused before anything in the
  worktree changes; the similarly spelled `/` path is never written in its place.
  The same refusal covers any other recorded name Windows cannot address as
  written: a reserved device name such as `CON`, a name holding `:`, `?`, `*` or
  another character Windows forbids, or one ending in a dot or space.
  The limit also applies to such a name already in a Windows worktree, which
  NTFS can hold when it was created through an extended namespace (`\\?\`): awa
  does not reach it that way, and never records another entry under its name. A
  scan that selects it — a checkpoint, a comparison with the current worktree, a
  run's input observation — stops with an error naming it. Rename it, or exclude
  it from awa's scope; an excluded name is not checked.
- case is preserved exactly in manifests and JSON. Manifests assume a
  case-sensitive filesystem; on a case-insensitive one, two paths that differ
  only by case map to a single file — awa does not detect that, so treat
  case-insensitive filesystems as best-effort.
- symlinks and hardlinks follow the scanner/checkpoint policy: symlinks are not
  followed by default (see `follow_symlinks` / `symlink_max_depth`), and a
  hardlink is treated as a regular file for content identity. On Windows a
  directory listing can keep stale size and time for one name of a hard-linked
  file after a write through another, so the scan reads a regular file's metadata
  from the file itself before trusting the index. Releases before that
  correction could record such a name with its previous size and hash; those
  checkpoints stay readable and unchanged, but cannot be certified as coherent
  observations of hard-linked files — take a fresh checkpoint rather than rely on
  them.
- a project root may be reached through a symbolic link — a linked working
  directory, or `--root` naming a link. Releases before the scan entered such a
  root walked nothing beneath it, on every platform, so a checkpoint taken that way
  could record an empty tree and `changes` could report every file as deleted.
  Those checkpoints stay readable and unchanged, but their completeness cannot be
  certified; take a fresh checkpoint rather than rely on them. Nothing needs
  deleting, and an empty checkpoint is not by itself a sign of this.
- a checkpoint records the project root it was taken from, as that operating
  system spells it. The root is history, not an address: a checkpoint recorded on
  another operating system is read with its recorded root unchanged, provided that
  root is absolute and clean in POSIX or Windows syntax, and every other check on
  the record still applies. awa never scans, reads, or restores through a recorded
  root; it always works through the project it is run in. Being readable does not
  mean a record can be reused or restored on another operating system, and moving
  a store between operating systems is not a supported workflow.
- on Windows, project operations through the device namespace (`\\.\C:\project`)
  are not supported. `awa init` can succeed through that spelling, but that does
  not mean later commands work; a checkpoint, for example, fails reading its lock.
  Use the ordinary spelling of the same directory (`C:\project`). The existing
  `.awa/` stays as it is: nothing needs deleting or re-initializing. This limit
  is about the `\\.\` prefix only; UNC (`\\host\share\...`) and long-path
  (`\\?\C:\...`) spellings are separate forms it does not describe.
- `.awa/` is assumed to be local, private state on the same filesystem as the
  project.
- `.awa/locks/staging` is where awa prepares a lock token before publishing it.
  A release that predates it, run after a downgrade, may report that directory
  as an unrecognized lock and refuse `awa gc` and `awa doctor --repair`. That is
  not damage to any evidence: continue with a release that understands this
  layout rather than deleting anything under `.awa/locks` while another awa
  command may be using it.

## Environment names and locale across platforms

- environment variable names are case-sensitive on Unix and case-insensitive on
  Windows. `[run].env_allowlist` therefore rejects names that differ only by case
  on every platform, so one committed `awa.toml` behaves the same everywhere.
- the POSIX locale variables (`LANG`, `LC_*`, `LANGUAGE`) are in the built-in
  baseline on every platform, including Windows, because being in the baseline
  means "inherit whatever the parent has". A Windows process usually has none of
  them, so nothing is passed and each is keyed as unset; a Windows process that
  does define one — under a POSIX-flavored shell or a cross-platform toolchain —
  has it passed through unchanged. awa never invents a POSIX locale value on a
  platform that does not use one.

## See also

- [awa help install](install.md)
- [awa help privacy](privacy.md)
- [awa help doctor](doctor.md)
- [awa help troubleshooting](troubleshooting.md)
