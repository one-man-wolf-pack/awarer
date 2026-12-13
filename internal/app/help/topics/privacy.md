# awa local evidence and privacy

awa keeps durable local evidence under `.awa/` so you can review, replay, and
audit work. That evidence is useful, but it means `.awa/` must stay private and
untracked.

## What `.awa/` stores

- checkpoint manifests and, when `store_file_contents` is on (default), the
  contents of files `[checkpoint] hash_only_patterns` does not select, as
  content-addressed blobs;
- run cache/history: the command line, cwd, exit status, timings, and captured
  stdout/stderr;
- the run key inputs and diagnostics;
- for each checkpoint and recorded run, the names of excluded paths the scan met:
  ignored files, pruned directories, and out-of-scope or protected entries. Only
  the name is kept — never content, hashes, or sizes, and nothing below a pruned
  directory — but a name can itself be sensitive. It is what lets restore and
  `awa state compare` tell "excluded" from "absent".

Three facts combine: a checkpoint always covers untracked files, checkpoints
store file contents by default, and `.gitignore` is not an input boundary (see
[awa help ignores](ignores.md)). So a gitignored, never-committed file — a key,
a credentials file, a seeded fixture database — is inside the scanned scope and
its bytes can be stored as a checkpoint blob.
Deleting the file from the worktree later does not remove it from an older
checkpoint. If that is not what you want for a path, select it for hash-only
retention or exclude it deliberately rather than rely on git ignoring it.

## Env files: identity, not bytes

`[checkpoint] hash_only_patterns` selects files a new checkpoint records
hash-only: content hash and metadata, no bytes. The default selects conventional
env files — `.env`, `.env.*`, and `*.env` at any depth — except `.env.example`,
`.env.sample`, and `.env.template`. Those exceptions are naming conventions, not
proof a file holds no secret, and any other secret-bearing name needs a pattern
of your own.

- Selection is not exclusion. A selected file is still scanned, still shows in
  `awa changes`, and is still a run input, so editing it still invalidates a
  cached run. Excluding a path (see [awa help ignores](ignores.md)) keeps it out
  of positive evidence altogether.
- The price is capability: a newer checkpoint has no text diff and no restorable
  bytes for a selected file. Checkpoints are not backups of your env files.
- Patterns follow the shared rules in [awa help ignores](ignores.md). One with an
  inner slash is anchored to the project root, so `config/*.env` does not select
  `svc/config/a.env`; a malformed one is refused rather than ignored.
- Setting the key replaces the whole list; restate the defaults to keep them, or
  set `[]` to store env bytes again. The key and its default first shipped in
  `v0.4.0` — earlier binaries reject the key as unknown — and the default also
  applies to projects configured earlier, including an explicit
  `store_file_contents = true`.
- Nothing here removes bytes older checkpoints already stored; they keep them
  until `awa gc` retires those checkpoints or you delete `.awa/`.
- Selection is per path: an unselected file with identical content still stores
  those bytes.
- A hash is not encryption. A short or guessable value can be confirmed against
  its hash, and file metadata stays visible.
- `awa restore --apply` still captures the current bytes of every path it will
  replace, selected or not, so its undo works (see
  [awa help restore](restore.md)).

## What it does NOT store

- raw environment values. Allowlisted env values are keyed and passed to the
  child, but the durable record keeps only a redacted identity (presence plus a
  value fingerprint), never the raw value — so a secret in an allowlisted
  variable is not written to disk.

## The environment a wrapped command runs with

`awa run` does not hand the child your whole environment. It builds one: a built-in
baseline, plus whatever `[run].env_allowlist` adds, plus the names a matching
`[[run.required_env]]` declaration requires, plus a fixed fact awa injects — and
nothing else. Refusing full inheritance is what makes the cache honest. Every
value the child can see is in the cache key, so no variable can change a result
behind awa's back, and no unrelated secret in your shell reaches a wrapped command.

The baseline is what a command needs in order to run, and what decides how it reads
and writes text:

```text
PATH HOME USER LOGNAME SHELL TMPDIR TEMP TMP    execution
SystemRoot WINDIR COMSPEC PATHEXT               execution (Windows)
LANG LANGUAGE LC_ALL LC_COLLATE LC_CTYPE        locale
LC_MESSAGES LC_MONETARY LC_NUMERIC LC_TIME      locale
```

Locale is inherited exactly as you have it. awa passes the state it found —
unset stays unset, empty stays empty, a value is passed byte for byte — and never
forces UTF-8, never falls back to `C`, and never invents a value you did not set.
That matters because locale is not a preference: a reader that decodes UTF-8 under
your locale decodes US-ASCII without it. Each locale variable is keyed like any
other, so changing one is an honest cache miss rather than a silently different run.

Everything else is opt-in, by name: for every command in `[run].env_allowlist`,
or for one command in `[[run.required_env]]` (below). The shipped allowlist
is `["CI", "NODE_ENV"]`; add what your commands actually depend on:

```toml
[run]
env_allowlist = ["PYTHONPATH", "MY_TOOL_MODE"]
```

Setting a variable for one invocation does not bypass this: with
`NAME=value awa run -- <command>`, an undeclared `NAME` is dropped without a
message. `awa config effective` shows what every child gets
(`effective_env_allowlist`, `injected_env`); a command a `required_env`
declaration selects also gets that declaration's names, so for it that list is
not the complete set. Adding a name is a project policy change. Do not move a
value onto the wrapped command line instead: argv is stored verbatim.

Some families are deliberately never in the baseline, because inheriting them by
default would be wrong for most projects:

```text
tokens, keys, passwords, SSH_AUTH_SOCK, cloud   credentials and capabilities
LD_PRELOAD, DYLD_*, BASH_ENV, NODE_OPTIONS      loads or runs extra code
GOFLAGS, CARGO_HOME, JAVA_HOME, PYTHONPATH      toolchain settings
XDG_CONFIG_HOME, XDG_CACHE_HOME, XDG_DATA_HOME  external config and cache roots
http_proxy, SSL_CERT_FILE, npm registry vars    network trust
EDITOR, PAGER, TERM, COLUMNS                    interactive shaping
```

You can allowlist any of them when a command genuinely needs it — that is a
deliberate decision, and `awa doctor` will say so for the names that carry secrets
or that can load code. A path-valued setting keeps one limit either way: awa keys
the value, not what lives behind it, so the contents of those directories stay
outside the evidence boundary and a cache hit does not prove they are unchanged.
`PYTHONPATH` is the worked example, and why it is not a default: awa can tell that
the path string is the same, never that the importable code behind it still is.

## Requiring a variable for one command

`env_allowlist` is optional: an unset name is passed as unset, and the run goes
ahead. When a result means nothing without a value, declare it (first shipped in
`v0.7.0`; earlier binaries reject the key as unknown):

```toml
[[run.required_env]]
argv = ["dotnet", "restore"]
cwd = "."
names = ["NUGET_PACKAGES"]
```

Each name is passed to that one invocation, and keyed, with no allowlist entry.
If one is unset or empty, `awa run` exits 1 before any probe, observation, cache
lookup, replay, or execution, under `--record`, `--no-cache` and `--refresh` too,
and records nothing. `awa run explain` reports `refused` with reason
`env-requirement-unmet`; `run ls` never lists the run as reusable.

Selection is exact: complete argv and cwd, as for validation policies, so
`dotnet restore --force` is not covered. Declare it first: awa cannot tell
`NAME=v awa run ...` from your shell. For a one-off check, put the declaration in
`.awa/config.toml`; a list there replaces the shared one. Names only, never values.
Transmission is not isolation: awa cannot show the tool used the variable or what
is behind the path.

## The `AWA_RUN` marker

Every child awa actually executes receives exactly:

```text
AWA_RUN=1
```

It lets a cooperative tool notice it is running under the wrapper — to pick quieter
output, say. It is advisory and nothing more. Any process can set it, so it proves
nothing: not that awa is present, not that a run record exists, not that anything is
supervised. Never treat it as authentication or as permission to skip a check. It is
fixed on purpose: no run id, timestamp, or store path travels through the
environment. It is reserved, so `env_allowlist` rejects the name, and a cache hit
executes no child and injects nothing.

Treat captured output as evidence, not as sanitized text: stdout/stderr are
stored verbatim, so a command that prints a secret stores that secret. awa does
not redact command output (that would hide real compiler/test evidence). If
output exceeds the capture limit it is stored truncated and every surface says
so ("stored ... is incomplete evidence — N bytes omitted"); a truncated payload
is never presented as complete.

Validation-policy identity probes are the exception: their stdout and stderr are
never stored or shown, only each probe's status and a fingerprint of its stdout
(`awa help validation`). A fingerprint is not encryption, and the probe's argv
is stored like any other config value.

## Keep `.awa/` private and untracked

- awa creates `.awa/` and everything in it owner-private; do not widen it. On
  Windows privacy is whatever the directory's ACLs grant: awa neither sets nor
  inspects them, and doctor reports `windows-acl-unassessed` rather than a result.
- `.awa/.gitignore` keeps the directory out of git; `checkpoint`, `run`,
  `restore`, and `status` restore it when missing, and `awa doctor` reports if
  it is missing or ineffective.
  awa never edits your repository-root `.gitignore`.
- `awa doctor` also flags secret-looking env allowlist names, a secret-looking
  top-level file a checkpoint would store bytes for, overly broad Unix
  permissions, and nested or ancestor `.awa` markers. That file check covers a
  short list of root-level names only; its silence says nothing about the rest of the project,
  older checkpoints, or captured run output.

Before you copy, snapshot, or share a repository, remember `.awa/` travels with
it:

```text
awa doctor              # check guard, permissions, and root hygiene
awa gc                  # reclaim unreferenced evidence
rm -rf .awa             # discard all history: stop awa first (awa help install)
```

Deleting the directory also removes the private `.awa/config.toml` layer, which
lives inside it; a committed `awa.toml` and `.awaignore` are outside `.awa/` and
survive, as does an opt-in probe grant held outside the project
(`awa config probes revoke` withdraws it). `awa gc` is a retention tool, not a
sanitizer: it reclaims only what no retained checkpoint or run references, and
keeps the latest checkpoint and the keep-last window. If the goal is that
nothing leaves with the copy, delete the directory or ship a fresh `git clone`
rather than a directory copy.

## Restore recovery observations

An applied `awa restore` records the worktree state it overwrote — including file
content — under `.awa/restores/`, so the restore can be undone. That means it is
evidence of the same kind as a checkpoint's blobs: private, owner-only, and never
to be committed. It is retained under `[gc].keep_restores_for` (default `14d`),
so ordinary `awa gc` reclaims it in time; `awa gc --older-than` reclaims it
sooner. See [awa help restore](restore.md).

## See also

- [awa help doctor](doctor.md)
- [awa help run](run.md)
- [awa help inspect](inspect.md)
- [awa help ignores](ignores.md)
- [awa help gc](gc.md)
