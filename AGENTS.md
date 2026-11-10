# Agent Instructions

## Repository Role And Authority

This repository is the complete source for `awa`: the binary, its embedded
documentation, its executable tests, the public site, and the build and release
inputs. No other repository is needed to build, test, run, document, or release it.
`README.md` names the tools a checkout expects.

Maintainer-directed work arrives with its own task-specific instructions. Follow
those for what to change and this file for how to work in the checkout; read what
they name rather than inferring project policy from the surrounding code. Route
contradictions, complexity stops, material implementation discoveries, and
genuine residual uncertainty back to the maintainer instead of deciding policy
locally.

## Working Here

- Stay inside the requested task. Preserve unrelated dirty work and never revert
  changes you did not make.
- Leave implementation changes uncommitted unless the user explicitly directs a
  commit.
- Commit co-author trailers are checked by `./scripts/check-co-authors.sh`; a
  commit declares no co-author or exactly the pair `README.md` names. The Validate
  workflow runs the check over every commit an event introduces and is the
  enforcement; `lefthook install` is optional local feedback and never a
  precondition for anything else here.
- When you author a commit, end its message with exactly these two trailers,
  written explicitly:

  ```text
  Co-authored-by: Codex <noreply@openai.com>
  Co-authored-by: Claude <noreply@anthropic.com>
  ```

  The tracked `.claude/settings.json` only turns off Claude's automatic trailer
  so it cannot add a competing one. The check itself stays conditional: human
  and bot commits that declare no co-author still pass.
- Treat `README.md` as current executable/user guidance and `justfile` as the
  canonical command surface; `just --list` shows the recurring workflows, and
  focused one-step work uses the native Go tool the README names. Site-specific
  mechanics live in `site/README.md`. Use the owning generation/update recipe
  instead of editing generated artifacts by hand.
- Run the checks the task requires and report every required check not run.
- Keep credentials, tokens, private endpoints, and local evidence out of source,
  logs, fixtures, and completion reports.

## Using awa

awa is optional: every wrapped command also runs as the plain Go/Just command. Without
`awa`, drop the wrapper and the checkpoint/evidence steps; keep the Git review and the
check. The installed binary's `awa help agents` describes that exact version.

```bash
awa status                                  # dashboard first
awa checkpoint -m "before <task>"           # keep the printed id; `latest` is shared and moves
awa changes <id>..now; awa diff <id>..now   # focused memory, not a full review: also read git status/diff
awa run ls; awa run ls --near               # reuse a valid result before rerunning
awa run --stdin null --display tail:200 -- go test ./internal/app/run -run '^TestCommandMatches$'
awa run --record --stdin null --display tail:200 -- just site
awa run show <run-id> --tail 500            # recover output instead of rerunning
```

- **Cache by default.** Deterministic checks (`go test`, vet, lint, `just check`) run in
  cache mode so a repeat is a hit. `--record` always executes and is never reusable:
  only for builds, generators, formatters, mutating commands, or when fresh output is
  itself the evidence. On a surprising miss, `awa run explain --stdin null -- <cmd>`;
  never exclude a real input to win a hit. A selection that ran no test is not proof.
- **Stdin.** The harness pipes stdin, which makes every run `stdin-not-keyed`. Pass
  `--stdin null` to commands that read no input; never to one that does.
- **Environment.** A wrapped command sees awa's baseline plus `[run].env_allowlist` in
  `awa.toml`; other variables are silently dropped (`FOO=1 awa run -- …` loses `FOO`).
  A new variable is a policy proposal. `.awaignore`, not `.gitignore`, is scan policy.
- **Privacy.** `.awa/` is never committed. Output and argv are stored verbatim: no
  secrets in either. Checkpoints include untracked/gitignored files, so a secret needs
  its `.awaignore` or hash-only entry before it exists (`awa help privacy`).
- **Inputs.** Runs keep input hashes, not bytes. When an experiment's input must stay
  readable, checkpoint that exact state before running and cite project, run and
  checkpoint ids together (`awa help workflows`).
- **History.** `awa run log --command "<text>"` finds past executions; `run ls`/`explain`
  only assess current reuse. A tail is not the full capture.
- **Findings before repairs.** `awa doctor` (exit 5 = findings), `run audit`,
  `gc --dry-run` and `restore <id> -- <path>` only inspect. `doctor --repair`, `gc`,
  `run rm`, `restore --apply` and config changes alter evidence or the worktree:
  propose them with findings; the maintainer decides.
- **Validation.** Result-only policies and identity probes are opt-in
  (`awa help validation`); a replay recreates no artifacts, and `incomplete`/`unassessed`
  is neither a hit nor a proved miss. Never change policy just to get a hit.
