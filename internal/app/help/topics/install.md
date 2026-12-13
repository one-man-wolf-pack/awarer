# installing, verifying, and upgrading awa

`awa` is one static binary. It has no runtime dependencies, no daemon, no
background service, no network calls, and no telemetry. Installing it means
putting one file on `PATH`; removing it means deleting that file.

A release reaches you two ways: a maintained Homebrew formula on macOS and
Linux, or a release archive on every supported platform. Both give you the same
release — Homebrew compiles it from the tagged source, the archive is the
prebuilt binary — and both report the same version. Building from source
yourself is documented further down and produces a development build rather
than a release.

On macOS the two paths do not carry the same minimum. The release archives are
built with Go 1.27 and need macOS 13 Ventura or later; the formula is compiled
by the Go that Homebrew installs as a build dependency, so it follows the macOS
versions Homebrew supports. See [awa help platform](platform.md) for the
published target list.

## Which version am I running

The installed binary knows exactly which version it is. Ask it, not a website:

```text
awa version
awa version --json
```

The human line reads `awa <version> (<short-commit>, <go-toolchain>)`. A build
that was not stamped by the release tooling reports the version `0.0.0-dev`;
treat that as "built from source", not as a release.

The JSON form carries the same facts in the standard envelope described in
[awa help json](json.md): `version` and `go` always, plus `revision` — the full
commit, not the shortened one — and `time` when the Go toolchain stamped VCS
metadata into the build. A release binary is built from a checkout and carries
both; one built from an extracted source tree has no VCS to read, so it reports
neither and its human line shows no commit in the parentheses.

`awa version` takes no global options other than `--json`: it never reads a
project, a config file, or `.awa/`, so it answers the same way anywhere. Root
`awa --version` is the same operation with the same output.

## Install with Homebrew

The formula is `awarer`; it installs `awa`. Use the fully qualified name because
the formula is in a third-party tap and Homebrew already assigns `awa` to another
application.

```text
brew install one-man-wolf-pack/tap/awarer
awa version
```

Homebrew builds `awa` from the released source. It installs Go itself as a build
dependency, so you do not install Go first, and it is a build dependency only —
the finished `awa` is still one static binary that depends on nothing at runtime.
The trade is time: compiling takes longer than downloading an archive. What you
get back is that the binary is built on your machine rather than downloaded, so
there is nothing for macOS to mark as quarantined and no `xattr` step belongs to
this path.

Upgrading is Homebrew's ordinary flow — refresh the tap, then upgrade by name:

```text
brew update
brew upgrade awarer
```

Removing it is the counterpart:

```text
brew uninstall awarer
```

Homebrew compiles the same immutable release tag and commit the archives below
are built from, and the binary it produces reports that same version. Its bytes
still differ from the archive's binary: the formula builds with Homebrew's Go and
passes the linker flags in another order, and either changes the output. The
checksummed GitHub Release archives stay the authority for which versions exist
and what prebuilt bytes they contain. Homebrew covers macOS and Linux — use the
archive on Windows and FreeBSD.

## Install from a release archive

Each tagged release publishes one archive per supported target and one SHA-256
checksum file, attached as assets to that tag's release:

```text
https://github.com/one-man-wolf-pack/awarer
https://github.com/one-man-wolf-pack/awarer/releases
```

The first is the source repository, the second is where the release assets live
and is the authority for the archives described below.

A release appears before its assets are attached, and a failed publication can
leave it visible without them. Install from an archive only when the release
lists every target's archive and the checksum file; otherwise wait, or use the
previous complete release.

Archives are named
`awa_<version>_<goos>_<goarch>.tar.gz`, except Windows, which uses
`awa_<version>_windows_amd64.zip`. In an asset name `<version>` is the release
tag with its leading `v` removed, so tag `v1.2.3` publishes
`awa_1.2.3_linux_amd64.tar.gz` — while the binary inside reports the tag as it
is, `awa v1.2.3`. `<goos>` and `<goarch>` are the Go platform names —
`linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64`, `windows/amd64`,
and `freebsd/amd64` are the supported set. On macOS, `uname -m` reports `arm64`
for Apple silicon and `x86_64` for `amd64`.

Download the archive for your platform together with the checksum file
`awa_<version>_checksums.txt`, verify, then extract:

```text
sha256sum --check --ignore-missing awa_1.2.3_checksums.txt       # Linux
shasum -a 256 --check --ignore-missing awa_1.2.3_checksums.txt   # macOS
```

`--ignore-missing` is needed because the checksum file covers every target's
archive and you downloaded one. On Windows, compare the digest yourself with
PowerShell `Get-FileHash <file> -Algorithm SHA256` or
`certutil -hashfile <file> SHA256` against the matching line in that file.

Each archive contains exactly the `awa` binary (`awa.exe` on Windows),
`README.md`, `LICENSE`, and `THIRD_PARTY_NOTICES`. Move the binary somewhere on
`PATH` and confirm it runs:

```text
awa version
```

A copy downloaded through a browser on macOS carries a quarantine attribute, and
Gatekeeper refuses to run it until that attribute is cleared:

```text
xattr -d com.apple.quarantine <path-to-awa>
```

On Windows, SmartScreen may warn on first run. Clearing either is you deciding to
trust the copy you just verified — the checksum did not decide it for you, so do
it after the checksum matched, not before.

The third-party components linked into the binary are inventoried in the
`THIRD_PARTY_NOTICES` file inside every archive.

## What the checksum does and does not prove

The checksum file is an integrity manifest. It proves that the bytes you
downloaded are the bytes that were published. It is not a publisher identity: a
checksum file can be recomputed over any set of files by whoever writes them, so
it cannot certify who produced the release or that the set is the intended one.

Signing and attestation are deliberately out of scope for now. The current
provenance is the checksum file plus the binary's own version and commit
stamping.

## Rebuilding a release to compare

An independent check is a rebuild: compile the tagged source with the release's
build inputs and compare your binary with the one inside the archive, not with
the archive file. The inputs are the release tag, a clean checkout of it, the Go
version the release binary reports in `awa version`, and the flags in that tag's
`.goreleaser.yaml`. For tag `v1.2.3` on `linux/amd64`, with those flags:

```text
git clone https://github.com/one-man-wolf-pack/awarer.git
cd awarer && git checkout v1.2.3
GOTOOLCHAIN=<go-version-from-awa-version> CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
  go build -trimpath -o awa \
  -ldflags "-X awarer/internal/app.versionStamp=awa.version=v1.2.3 -s -w" ./cmd/awa
sha256sum awa <path-to-extracted-awa>
```

Matching digests are evidence from your rebuild, not a signature or attestation.
A different Go version, flag or flag order, target, a modified or extracted
source tree (no VCS stamp), or a Homebrew build produces different bytes, so a
mismatch from changed inputs proves nothing about the release. Byte-identical
output from arbitrary builds, and reproducible archive files, are not promised.

## Build from source

```text
go build -o awa ./cmd/awa
```

Building needs Go 1.26 or newer — the exact floor is the `go` line in `go.mod`,
which the toolchain enforces for you. The produced binary needs nothing. The
module path is local, so there is no `go install <import-path>` form, and a
source-built binary reports `0.0.0-dev`. Homebrew compiles the same source but
stamps the release tag it selected, which is why what it installs reports a
release version and this does not.

What a source-built binary needs to run follows the Go toolchain that compiled
it, not the release archives: normal Go selection may use an installed toolchain
newer than the one `go.mod` names, and `GOTOOLCHAIN=local` uses the installed one
whatever it is.

## Upgrade

Upgrading is replacing the binary, through Homebrew or a newer archive as above.
There is no daemon, registry, or migration step, and nothing to delete or reset
before or after.

Project state lives in the project: your worktree, `awa.toml`, `.awaignore`, and
`.awa/`. The one per-user exception is opt-in: approved identity probes are
recorded as a grant in the OS user config directory, under `awa/probe-grants`
([awa help validation](validation.md)), and an upgrade leaves it in place.

Retained evidence from every public release since `v0.1.0` stays readable after
an upgrade, with no reset or reinitialization, and configuration those releases
accepted is still read, apart from narrow corrections the release notes name.
An older record keeps the capabilities it was written with
and is not rewritten to gain newer ones, such as path coverage
([awa help restore](restore.md)). After an upgrade, or after a repository was
moved, copied, or restored from a backup, run:

```text
awa doctor
```

A record in a format this awa does not read is incompatible, not corrupt:
`*-incompatible-format` in doctor, `*-incompatible` in `gc`. It normally comes
from a newer awa — after a downgrade, or with two versions installed (ask each
tool's `awa version`). The answer is a binary that reads it, not deletion. Until
then it is kept: never reusable, migrated, or quarantined, and `awa gc` neither
reclaims it nor sweeps blobs while it remains.

A malformed record in a supported format is corruption: doctor names it, and
[awa help troubleshooting](troubleshooting.md) covers the next step. Removing
retained evidence is never part of an upgrade; `awa run rm <id>` removes one
stored run when you choose to.

Downgrading is replacing the binary with an older one. Records a newer awa wrote
stay unreadable to it, and intact, until a version that reads them returns.

## Discarding all local history

Nothing above needs this. Do it only when you deliberately want the project's
whole local history gone:

1. Stop every awa process using the project — a running `awa run`, a `gc`, an
   agent shell. Deleting a live process's lock can leave a half-written store.
2. Change to the project root, the directory that contains `.awa/`, and delete
   that directory there:

```text
rm -rf .awa
```

This permanently loses every checkpoint, every run and its captured output,
every restore undo observation, and the private `.awa/config.toml` layer. Your
worktree, git history, `awa.toml`, `.awaignore`, and any probe grant outside the
project stay. The next `awa init` creates an empty store.

## See also

- [awa help quickstart](quickstart.md)
- [awa help platform](platform.md)
- [awa help doctor](doctor.md)
- [awa help json](json.md)
