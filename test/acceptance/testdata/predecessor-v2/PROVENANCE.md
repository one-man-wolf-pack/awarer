# Generation-2 run evidence written by `v0.4.1`

`records/` holds the run store of a synthetic project, written by the published
`v0.4.1` release. `v0.4.1` writes run metadata generation 2: an exclusion frontier
beside each observation, and no validation policy or identity probes. The bytes are
the writer's own and were not edited. `SHA256SUMS` lists them, and the acceptance
scenario checks it before it reads anything.

## Producer

- Release asset `awa_0.4.1_darwin_arm64.tar.gz` from the `v0.4.1` GitHub release,
  SHA-256 `c7a8b2adfbe92079938e445ffc8ddb9fd9647a6425778da799afba6af6803f95`. This
  matches the release's `awa_0.4.1_checksums.txt`.
- `awa version`: `awa v0.4.1 (21fa2a5, go1.27.2)`; platform `darwin/arm64`.
- Written on 2026-12-14.

Tests never execute this binary. Regular test runs need no network and no older release.

## Recipe

The script runs every awa command under `env -i`. The only values in the child
environment are `HOME` and `TMPDIR`, which point under the synthetic work tree,
`PATH=/usr/bin:/bin` and `LANG=C`, so every set variable's recorded identity
fingerprints a synthetic value. Stdin is `/dev/null`, so the first run is keyed and
reusable.

```sh
#!/bin/sh
# usage: produce.sh <awa v0.4.1 binary>; writes the project under /tmp/awa-v2-fixture
set -eu
AWA=$1
W=/tmp/awa-v2-fixture
test ! -e "$W"
mkdir -p "$W/home" "$W/tmp" "$W/project/excluded"
cd "$W/project"
printf 'synthetic input\n' > input.txt
printf 'outside the observed scope\n' > excluded/note.txt
printf '/excluded/\n' > .awaignore
x() { env -i HOME="$W/home" TMPDIR="$W/tmp" PATH=/usr/bin:/bin LANG=C "$AWA" "$@" </dev/null; }
x version
x init
x run -- sh -c 'printf "fixture stdout\n"; printf "fixture stderr\n" >&2'
x run -- sh -c 'printf made > made.txt'
```

Copy `.awa/runs/entries` and `.awa/runs/keys` into `records/runs/`, then regenerate
`SHA256SUMS` from this directory with `find records -type f | sort | xargs shasum -a 256`.
A rerun gives new run ids, timestamps and inode facts, so it is a new fixture: update
the identifiers the tests name in the same change.

## Retained

- `18f120a8e2e55b18fd32b88503e46e2c` (`printf` to both streams): published reusable.
  Its key pointer `records/runs/keys/blake3/a0/a027…5e1e.json` is kept because it is
  reachable from that run.
- `18f120a8e81577305531befa335c22ca` (creates `made.txt`): history only, not reusable
  (`mutated-state`). Its after observation has the extra path.

Each entry keeps `meta.json`, both payloads, and both observations' manifest and
frontier. The frontier records the `.awa` and `excluded` boundaries.

Omitted: the project's worktree, its `.awa/.gitignore`, and the derived
`indexes/worktree.sqlite`. `awa init` wrote no config file and no checkpoint.
