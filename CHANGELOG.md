# Changelog

## [0.9.0](https://github.com/one-man-wolf-pack/awarer/compare/v0.8.0...v0.9.0) (2026-12-30)


### Features

* **run:** add --record-skip-effect-dir for record-only effect omissions ([fd02bb5](https://github.com/one-man-wolf-pack/awarer/commit/fd02bb5c9835c967863ee95daa782cca1b6cd444))


### Bug Fixes

* **blobstore:** report a failed shard sync after linking a blob ([7fa76e0](https://github.com/one-man-wolf-pack/awarer/commit/7fa76e040efffe905dd68f29ce8b114e81d4b9c3))
* **checkpoint:** stop publication when interrupted after the scan ([6576b4c](https://github.com/one-man-wolf-pack/awarer/commit/6576b4ca1a4b3595069ed50971d4aefccf9b815f))
* **cli:** make status follow-ups and usage errors actionable ([b8a18b7](https://github.com/one-man-wolf-pack/awarer/commit/b8a18b750f1cb7facf8853808985d565f5ddfff4))
* **cli:** open the writer index under its lock and recover corruption ([e369b01](https://github.com/one-man-wolf-pack/awarer/commit/e369b012c600d630781012e229d51f0884d9064c))
* **cli:** print restore actions that copy back as the same invocation ([d314909](https://github.com/one-man-wolf-pack/awarer/commit/d3149094e0fefae849191850efeda77a655e3e4e))
* **cli:** visibly escape structured human evidence fields ([535373a](https://github.com/one-man-wolf-pack/awarer/commit/535373ac2a1d6d3f2265553591a9a51d6d0a896f))
* **compare:** bound diff reads, stream summaries, keep rename modes ([b1af6e6](https://github.com/one-man-wolf-pack/awarer/commit/b1af6e6f6e360c9871b1fd76769f5940219f0df1))
* **config:** encode empty required config arrays as [] ([1c37659](https://github.com/one-man-wolf-pack/awarer/commit/1c37659c43b799cadc082376a9c105a47ddcbcfa))
* **config:** name rejected durations and TOML error locations ([79bc4cf](https://github.com/one-man-wolf-pack/awarer/commit/79bc4cf37bb0a0ca6514fc0bd11a3837196b9286))
* **config:** render template defaults as typed, activatable TOML ([138a004](https://github.com/one-man-wolf-pack/awarer/commit/138a00450999ff29ee7ae86fb2cde41eef6ac6c1))
* **docs:** give the exit-code guidance and reference distinct titles ([6fdee45](https://github.com/one-man-wolf-pack/awarer/commit/6fdee457f14fa5267a9fba586ac88616048b217f))
* **evidence:** point unreadable evidence at a newer binary, not a reset ([68b4b98](https://github.com/one-man-wolf-pack/awarer/commit/68b4b988a4477602a58c76f1d3901ffa498b0e80))
* **gc:** verify retained manifests before blob sweep ([f57c0b8](https://github.com/one-man-wolf-pack/awarer/commit/f57c0b8ee4b23196fe34fd955f95a3d4b01fa449))
* **homebrew:** validate the whole tag and revision before rendering ([356a49d](https://github.com/one-man-wolf-pack/awarer/commit/356a49d17347b826a8ca55e7c73f0fee4570a601))
* **liccheck:** read the prepared module cache and name its preparation ([169c331](https://github.com/one-man-wolf-pack/awarer/commit/169c3313809f4319ffe3b5969eb560763eadcca1))
* **lockfile:** open a concurrently created exclusive lock on macOS ([a569071](https://github.com/one-man-wolf-pack/awarer/commit/a569071d6cec8d06452cac5757cf62bcf3f90d0f))
* **lockfile:** recover dead Windows lock owners and stage tokens off the lock namespace ([0bcee98](https://github.com/one-man-wolf-pack/awarer/commit/0bcee9879b5203241029b21555b6474b7cffc48f))
* **lockfile:** report an interrupted lock wait as an interruption ([9a315c3](https://github.com/one-man-wolf-pack/awarer/commit/9a315c3e9eb46fb14466de27e590aca0e3e32a77))
* **output:** retain short payload writes and observe streamed delivery ([c73fe50](https://github.com/one-man-wolf-pack/awarer/commit/c73fe50fe21aff0be10372fe2270d4ebf1710994))
* **process:** keep a started command's known outcome when its wait fails ([6772087](https://github.com/one-man-wolf-pack/awarer/commit/67720877e1cb45493d9341c50582d7855b7f309e))
* **restore:** refuse known Windows destination obstacles in the shared plan ([16480c0](https://github.com/one-man-wolf-pack/awarer/commit/16480c023f2ab4d32c4560f82a9207d65a5eb5fd))
* **run:** make run inspection and corrupt replay failures actionable ([5cc5599](https://github.com/one-man-wolf-pack/awarer/commit/5cc5599069ff026b5006c896b0fac7548c79bc2b))
* **run:** report completed work when recording or output delivery fails ([bc2e125](https://github.com/one-man-wolf-pack/awarer/commit/bc2e12574aaaa01ed5ee22b6dcdb1ec2d7d7057f))
* **site:** hide the script-only theme toggle and outline it legibly ([fd2ebe7](https://github.com/one-man-wolf-pack/awarer/commit/fd2ebe7f79af86e17bfd432001accd2b2a20ffd5))
* **site:** name the header navigation landmark ([6343abe](https://github.com/one-man-wolf-pack/awarer/commit/6343abeb4bcf5183c90fbabc341432143d1c867a))
* **site:** wrap long code lines instead of scrolling them ([d2aba85](https://github.com/one-man-wolf-pack/awarer/commit/d2aba856edec1ef0ff04ce69158afa0aa79686de))
* **sqliteindex:** classify and recover a corrupt worktree index ([cb06199](https://github.com/one-man-wolf-pack/awarer/commit/cb06199a462903105fd4f1a0166d8f692e88eb48))
* **worktree:** preserve literal Unix backslashes at the native boundary ([5c8d88d](https://github.com/one-man-wolf-pack/awarer/commit/5c8d88df5da4127026592e83517bccf23cd811f7))


### Documentation

* **help:** describe actual replay, upgrade and retention guarantees ([3d850a0](https://github.com/one-man-wolf-pack/awarer/commit/3d850a094bd770f0f75e4edab9d3683566ea773f))
* **help:** describe native backslash and Windows name limits ([fdbb134](https://github.com/one-man-wolf-pack/awarer/commit/fdbb13462b8e39b9b65fd48ef1e4796405ecbbea))
* **help:** document safe escaping in human evidence reports ([974a7f0](https://github.com/one-man-wolf-pack/awarer/commit/974a7f06a9040e994ba3f88008ce3cb2c90d883b))


### Tests

* **fsx:** witness exclusive publication preserves first bytes ([b90fede](https://github.com/one-man-wolf-pack/awarer/commit/b90fede90d8f1d9a16fe994e12c0cd60c09768ba))
* **restore:** witness recovery barriers gate worktree mutation ([c02ee46](https://github.com/one-man-wolf-pack/awarer/commit/c02ee46357297d1b7461de49eb9d1aed30ceb0e2))
* **restore:** witness the absence and revalidation guards at their owner ([0496db1](https://github.com/one-man-wolf-pack/awarer/commit/0496db16e684937b94d04053eeda178aaae68395))
* **runcache:** witness key framing, sensitivity and canonical vectors ([6e6d381](https://github.com/one-man-wolf-pack/awarer/commit/6e6d38110fa399c4279dafd8601e3bd249bc0eaf))
* **runstore:** retain v0.4.1 generation-2 run evidence ([6ee83eb](https://github.com/one-man-wolf-pack/awarer/commit/6ee83eb40c94281af86340d2e884e6392265aec2))
* **run:** witness same-length payload tampering fails the digest ([b887643](https://github.com/one-man-wolf-pack/awarer/commit/b88764372f89add004cf2fcf69874c5eb2f4ccc7))
* use platform env-key rules and stable restore journal identities ([e3d274c](https://github.com/one-man-wolf-pack/awarer/commit/e3d274c0569fdae1e35ca4402c13491a3ba1c19d))


### Build System

* prepare the module cache once per verification entrypoint ([8d2e924](https://github.com/one-man-wolf-pack/awarer/commit/8d2e924a4124a53aee664bb08e2c7a04b6e4dec3))


### Continuous Integration

* **release:** check out the release source by its fully qualified tag ([bf032d4](https://github.com/one-man-wolf-pack/awarer/commit/bf032d4a4d4c5bb2fdeeb43e688e860afeb6cfb8))
* run platform and Linux core test evidence fresh with visible skips ([063ed2f](https://github.com/one-man-wolf-pack/awarer/commit/063ed2fd98c48162a1318d2904ed53fac6acd227))

## [0.8.0](https://github.com/one-man-wolf-pack/awarer/compare/v0.7.0...v0.8.0) (2026-11-29)


### Features

* **cli:** add root awa --skill for the agent guide ([6b16ae6](https://github.com/one-man-wolf-pack/awarer/commit/6b16ae659bbb215f1b200b76a7b3c7bedea2c088))


### Bug Fixes

* **checkpoint:** read a recorded root as producer provenance ([7e9cd81](https://github.com/one-man-wolf-pack/awarer/commit/7e9cd81df864f46e924caa1fd1f737f49b8bce24))
* **index:** address Windows drive paths in SQLite file URIs ([3d48c71](https://github.com/one-man-wolf-pack/awarer/commit/3d48c715eac59920c55b3ddd4c9ef1c93b87b2fe))
* **run:** release the staged entry handle before publishing on Windows ([87d1ced](https://github.com/one-man-wolf-pack/awarer/commit/87d1ced8c2c7e55d0ee38374582354f6bd22509d))
* **windows:** check out every text file with LF ([8ca5fa2](https://github.com/one-man-wolf-pack/awarer/commit/8ca5fa2f1404be6b5ae79e72af4b975dc11eb440))
* **windows:** qualify ordinary functionality on Windows ([41df83c](https://github.com/one-man-wolf-pack/awarer/commit/41df83c4221a1094ff79389562d9cd8d1f166f8a))


### Documentation

* **agents:** add situational guidance before and after capture ([8c9ea72](https://github.com/one-man-wolf-pack/awarer/commit/8c9ea72dfdcdfd1e43e5e5d04f15a61a38e1a962))
* **agents:** default awa checks to cache mode ([abbf68b](https://github.com/one-man-wolf-pack/awarer/commit/abbf68be51a959859ef9ec00110906338c528059))
* **platform:** disclose the unsupported Windows device-namespace root ([a3f7693](https://github.com/one-man-wolf-pack/awarer/commit/a3f76937262c83308e1b6a4951140e7ca963b9d5))


### Build System

* **deps:** move to go1.27.4 and refresh Go modules ([2ed4bb0](https://github.com/one-man-wolf-pack/awarer/commit/2ed4bb0797104643598e5dc0a61e587e4f62d5c9))


### Continuous Integration

* refresh pinned actions and tool versions ([5ea30c0](https://github.com/one-man-wolf-pack/awarer/commit/5ea30c0101fa548a858947b9ab239bff277796bf))

## [0.7.0](https://github.com/one-man-wolf-pack/awarer/compare/v0.6.0...v0.7.0) (2026-11-10)


### Features

* **cli:** accept root awa --version as the version operation ([3da9567](https://github.com/one-man-wolf-pack/awarer/commit/3da9567d0a30af5fe21b6376574ca85c5c8de131))
* **run:** compact the run footer and neutralize status reuse wording ([4999f4b](https://github.com/one-man-wolf-pack/awarer/commit/4999f4b14d3462732abdd1ee41a84c961252bb78))
* **run:** require caller environment variables per command ([2201811](https://github.com/one-man-wolf-pack/awarer/commit/2201811153053e4ae6eac5cb1c1f4521152029ec))


### Bug Fixes

* **cli:** describe run mutation as a change during the run window ([74ad353](https://github.com/one-man-wolf-pack/awarer/commit/74ad3537cfb85ce9f62041b051031f2bab155fea))
* **diff:** render one-sided content against a run on the unread side ([beb2bbf](https://github.com/one-man-wolf-pack/awarer/commit/beb2bbf0b80adf0d3c4ef7cccbc480b788454a92))
* **review:** make the review-coverage note range-neutral ([3b8ba0b](https://github.com/one-man-wolf-pack/awarer/commit/3b8ba0b80f3c23120fcf29e6bc7ba975271a76c0))
* **run:** omit record-mode advice for explicit --record runs ([ad9afa4](https://github.com/one-man-wolf-pack/awarer/commit/ad9afa41eb25f23757b252682a601518f99f58b4))


### Documentation

* **agents:** update awa evidence guidance for v0.6.0 ([33649f6](https://github.com/one-man-wolf-pack/awarer/commit/33649f654749da3ac4c4d88da2383208afa607ec))
* **help:** add evidence capture and retrieval recipes ([6f21416](https://github.com/one-man-wolf-pack/awarer/commit/6f21416a6088871b14a1b884715a09dbf7bd8196))
* **help:** explain what a hash-only comparison label proves ([0c8a30c](https://github.com/one-man-wolf-pack/awarer/commit/0c8a30c5cc2e44803c86dd2f683586e18648ac6e))


### Tests

* **workflows:** accept the bumped release action pins ([14c0c42](https://github.com/one-man-wolf-pack/awarer/commit/14c0c425271f2ef6d3a64f2aa07fab8129d24f78))


### Build System

* **deps:** Bump the actions group across 1 directory with 3 updates ([628f497](https://github.com/one-man-wolf-pack/awarer/commit/628f49738a910be9730e0e3ef0e25f1524bdbf04))
* **deps:** Bump the go-dependencies group across 1 directory with 3 updates ([3058a25](https://github.com/one-man-wolf-pack/awarer/commit/3058a25d3ef2b9a519f5c759c69e20c08287e30a))
* **deps:** review licenses for the go-dependencies bump ([2d61ea1](https://github.com/one-man-wolf-pack/awarer/commit/2d61ea14434d7caa0887626cf21ed38b2f9bee98))

## [0.6.0](https://github.com/one-man-wolf-pack/awarer/compare/v0.5.0...v0.6.0) (2026-10-31)


### Features

* **cli:** bound human command previews in run listings ([11b3f9c](https://github.com/one-man-wolf-pack/awarer/commit/11b3f9c7e1d0e57cb566a523857ab34ab0af5a11))
* **cli:** explain the missing side of added and deleted changes ([667b234](https://github.com/one-man-wolf-pack/awarer/commit/667b234edaf7432f96346c5e40199380c8417240))
* **cli:** point empty reuse listings and missing runs at retained history ([b59897b](https://github.com/one-man-wolf-pack/awarer/commit/b59897b577a7f05857f2ace72302af460b0a0ea6))
* **compare:** qualify the missing side of added and deleted entries ([53766cd](https://github.com/one-man-wolf-pack/awarer/commit/53766cddae2b0f127b8c470b42c122a9837701e1))


### Bug Fixes

* **cli:** show the full stored command escaped in run show and run rm ([b66771d](https://github.com/one-man-wolf-pack/awarer/commit/b66771d57284a609fcd04597e599c02b0b19462f))


### Documentation

* **agents:** refresh awa execution evidence guidance ([8d4cd23](https://github.com/one-man-wolf-pack/awarer/commit/8d4cd2362e0208dd9cb3cd9cf0dce4a83bc0cbe6))
* **cli:** describe run show output as on request ([fff7a31](https://github.com/one-man-wolf-pack/awarer/commit/fff7a31545af0cebbe54cda57b9e53e56d60f7a4))
* **help:** separate run history, metadata, output, and input bytes ([39ae3ae](https://github.com/one-man-wolf-pack/awarer/commit/39ae3ae90cdb8d06645031b231c26f3a7ee7b12f))

## [0.5.0](https://github.com/one-man-wolf-pack/awarer/compare/v0.4.1...v0.5.0) (2026-10-25)


### ⚠ BREAKING CHANGES

* **run:** with an approved identity probe whose facts are not yet acquired, `awa run explain --json` returns outcome `incomplete` / reason `external-facts-unacquired` with `current.key` and `current.cacheable` null, a new `current.assessment`, and `exact_match.assessment: "current-identity-unavailable"` (exists/healthy null) instead of exiting non-zero; `awa run ls --json` adds `assessment` and `unassessed`; `awa status --json` adds `review.runs.assessment`, `known_reusable`, `known_near` and `unassessed`, and sets `review.runs.reusable`/`near` to null for an incomplete window. Complete documents keep their values. A reader that decodes null as false or 0 misreads unknown.
* **run:** `awa run explain --from-run` (or `--last` when its selected run turns corrupt before it is read) on a run with corrupt metadata now exits 5 with empty stdout instead of exiting 0 with a `run.explain` document whose `current` fields are empty. Successful document schemas are unchanged.
* **run:** `awa run explain --json` adds `exact_match.assessment`, and `exact_match.exists` / `exact_match.healthy` may now be `null` when the entry could not be read or verified. A reader that decodes `null` as `false` misreads unknown as absent or unhealthy. Complete assessments keep their previous values.

### Features

* **config:** authorize identity probes with an operator-held grant ([6e614a5](https://github.com/one-man-wolf-pack/awarer/commit/6e614a5d93c40e426077691e908add26c3e3b564))
* **fsx:** open grant-store nodes without waiting on special files ([0834ae7](https://github.com/one-man-wolf-pack/awarer/commit/0834ae78ae5a5b9833162624b6a8e1da27e875f3))
* **run:** key a named validation policy on granted identity probe reports ([f43e81c](https://github.com/one-man-wolf-pack/awarer/commit/f43e81cfee82cd98da55b008b4341931abe5c24a))
* **run:** replay a named validation policy's result without observing its declared directories ([f8963e4](https://github.com/one-man-wolf-pack/awarer/commit/f8963e4c743f2dcf396ea7fc2be591d2dbd4d292))


### Bug Fixes

* **fsx:** keep the grant-store kind check lint-clean on linux ([61e105e](https://github.com/one-man-wolf-pack/awarer/commit/61e105ea767ac48b7cd4cb3c684716b145d7dc7b))
* **run:** fail run explain when the selected stored run's metadata is corrupt ([aefdc3c](https://github.com/one-man-wolf-pack/awarer/commit/aefdc3c910e6eee21824eda4f6c3350105814dea))
* **run:** report an unreadable exact entry in run explain as unknown, not absent ([dce16b6](https://github.com/one-man-wolf-pack/awarer/commit/dce16b697f32f8de8cc2dc5b213f658800aff6e6))
* **run:** report unacquired identity facts as an incomplete assessment ([bd387db](https://github.com/one-man-wolf-pack/awarer/commit/bd387db7acef99c71f936a3611effd4cd9cd7697))


### Documentation

* condense the agent awa guide and show focused Go test selection ([bfb1bd5](https://github.com/one-man-wolf-pack/awarer/commit/bfb1bd5aec0cf1d8fafd40971081ac1935619cda))
* **help:** lead the agent guide with retained execution results ([9b86ba1](https://github.com/one-man-wolf-pack/awarer/commit/9b86ba1a557de58f576d9d0be16da82b60f8eb31))
* **help:** reconcile validation, assessment, and JSON evolution guidance ([7d3b73d](https://github.com/one-man-wolf-pack/awarer/commit/7d3b73d7f4d2dd08a57b3c1533e06a32506ec5ba))


### Miscellaneous Chores

* track shared Claude settings that disable automatic commit attribution ([3a62d8f](https://github.com/one-man-wolf-pack/awarer/commit/3a62d8f18f514ca8531f82727db68cc3b055d905))

## [0.4.1](https://github.com/one-man-wolf-pack/awarer/compare/v0.4.0...v0.4.1) (2026-10-11)


### Bug Fixes

* **run:** match --command against the full recorded command line ([4c3336c](https://github.com/one-man-wolf-pack/awarer/commit/4c3336c0b8080476cea5361ba8974d18fd73092a))


### Miscellaneous Chores

* share this checkout's awa policy and refresh the agent guidance ([17dcf9e](https://github.com/one-man-wolf-pack/awarer/commit/17dcf9ed8e18997bd0431b2c5246c778ffb60502))

## [0.4.0](https://github.com/one-man-wolf-pack/awarer/compare/v0.3.2...v0.4.0) (2026-10-10)


### ⚠ BREAKING CHANGES

* **patterns:** the same pattern text can select different paths than before. A `?` now excludes or keeps hash-only more than it did, and an inner-slash pattern such as `config/*.env` no longer applies below the project root, so nested files it used to cover are scanned and, for hash_only_patterns, store their bytes again.
* **restore:** restore deletes a path only when the source's recorded coverage proves it absent, and refuses a create whose destination exists but is hidden. Checkpoints, runs, and recovery observations from earlier releases stay readable: their positive entries, deltas, and owned bytes remain usable, but they cannot prove absence, so dependent deletions, `--all`, and undo from such a record can refuse with `absence-unproved`. `awa state compare` reports `incomparable` / `absence-unproved` for distinct earlier observations, including both sides of one run, even when their tree hashes match; the same record still compares equal. New records keep excluded path names (never their content), and older awa binaries are not guaranteed to read the new record formats.
* **run:** `audit` is now a reserved `awa run` subcommand. To run an executable named `audit` through awa, use `awa run -- audit`.

### Features

* **changes:** disclose the observation-delta basis and recorded scan configs ([c85da5f](https://github.com/one-man-wolf-pack/awarer/commit/c85da5fdad11cec2a406949515d88f02eb2af330))
* **checkpoint:** keep selected files hash-only, env files by default ([8fedd4a](https://github.com/one-man-wolf-pack/awarer/commit/8fedd4a905fb47054dbe96c9eaa4d7470c999cc9))
* **doctor:** advise when the .awa store reaches a configured size ([30d2be9](https://github.com/one-man-wolf-pack/awarer/commit/30d2be991c43e3ba40aa00429803fac638368b50))
* **doctor:** audit watched effect roots with --capacity ([fc09364](https://github.com/one-man-wolf-pack/awarer/commit/fc09364727a159ffb88bfaf33d5d502f7893b4cd))
* **doctor:** diagnose and repair headerless checkpoint publication remnants ([aeef9fc](https://github.com/one-man-wolf-pack/awarer/commit/aeef9fc67edcf1a538b27e5eb95f90cbced9cfe7))
* **fsx:** size an open directory under native names with skipped subtrees ([889f041](https://github.com/one-man-wolf-pack/awarer/commit/889f041c93ae1676b240461dd031881ad64de4c1))
* **run:** accept --stdin null on run and command-mode explain ([15a319a](https://github.com/one-man-wolf-pack/awarer/commit/15a319a202561da0d225beaeb19e0b42d92d8894))
* **run:** audit recorded executions by primary stored reason ([63f1cab](https://github.com/one-man-wolf-pack/awarer/commit/63f1cab1d3c6d49954baf10a6df33cf468ab10dd))


### Bug Fixes

* **changes:** label a recovery operand in comparison JSON ([0b272c4](https://github.com/one-man-wolf-pack/awarer/commit/0b272c488b90a2a74afd2230abfa6077e5aded2e))
* **changes:** label comparison ignore sources as current configuration ([1f18e56](https://github.com/one-man-wolf-pack/awarer/commit/1f18e569d7b8aad39c276c95b6396adb8f647e61))
* **doctor:** report Ctrl+C during the repair lock wait as an interruption ([4f215a0](https://github.com/one-man-wolf-pack/awarer/commit/4f215a08b9ef53b3d0013e9cc5fee2fd47a6545a))
* **gc:** account logical bytes of whole deletion boundaries ([cd9a2a9](https://github.com/one-man-wolf-pack/awarer/commit/cd9a2a99f3ff59ddfb1befd90b7c562c8b68c7e2))
* **lockfile:** treat a lock released during a scan as gone, not unknown ([4602ba5](https://github.com/one-man-wolf-pack/awarer/commit/4602ba5cf7a1caf45c6927f5503d992ee4697388))
* **manifest:** keep a read failure delivered with the final row ([bea0796](https://github.com/one-man-wolf-pack/awarer/commit/bea0796493c143506a2e329c5e0c4af73868ce9d))
* **manifestsort:** fail a spill merge on a run read failure ([f242579](https://github.com/one-man-wolf-pack/awarer/commit/f242579545701a605b643246201222f92955471d))
* **patterns:** match exclusions and retention with Git's pattern format ([9450f0d](https://github.com/one-man-wolf-pack/awarer/commit/9450f0dc4271495b8e6d41071ee4fb401a7a5eb6))
* **restore:** prove path absence from recorded coverage ([03e7883](https://github.com/one-man-wolf-pack/awarer/commit/03e7883702a301767e2ea2ff5284761f65e09cdd))
* **restore:** refuse directory removal over known surviving children before mutation ([5a0f4ec](https://github.com/one-man-wolf-pack/awarer/commit/5a0f4ec7e0323dfe4bc247e1824ff95bafeff09e))


### Dependencies

* move the licence manifest to modernc.org/sqlite v1.60.1 ([d0452d1](https://github.com/one-man-wolf-pack/awarer/commit/d0452d13a67dfbc2cd3f893b55c60659226d37a6))


### Documentation

* **help:** add a maintenance topic for reviewing an existing setup ([baeffa7](https://github.com/one-man-wolf-pack/awarer/commit/baeffa7ac4cbeedbd73eefa579eeeab912b37fff))


### Tests

* **acceptance:** stop leaking build dirs and key cached results to the binary's sources ([8d06773](https://github.com/one-man-wolf-pack/awarer/commit/8d067732b5d4a0b252a65701a71b757fd4c699ff))


### Build System

* **deps:** Bump modernc.org/sqlite ([ec3a2ac](https://github.com/one-man-wolf-pack/awarer/commit/ec3a2aca7093274ebab11eddecc4f9d6044b1f92))
* **deps:** Bump vmactions/freebsd-vm ([8232031](https://github.com/one-man-wolf-pack/awarer/commit/8232031856009a810f954da4cdf116c6f08304bf))
* **lint:** stop requiring package comments ([352ba3a](https://github.com/one-man-wolf-pack/awarer/commit/352ba3aaf379d818fdafe3a6f8f3e6449a7beda2))
* use the go1.27.2 toolchain ([043fbcb](https://github.com/one-man-wolf-pack/awarer/commit/043fbcbe11e1b5df2148ef59121c59fb750df18d))


### Continuous Integration

* run the portable stdin wiring test on Windows and FreeBSD ([553a1b2](https://github.com/one-man-wolf-pack/awarer/commit/553a1b241e5f4244f18164af6dfa05896511d61d))

## [0.3.2](https://github.com/one-man-wolf-pack/awarer/compare/v0.3.1...v0.3.2) (2026-09-28)


### Dependencies

* move the licence manifest to the go-dependencies group bump ([4d19e8d](https://github.com/one-man-wolf-pack/awarer/commit/4d19e8d40d698790b2fc381ae43adffec026a0ec))
* update modernc.org/sqlite to v1.60.0 and the Go toolchain to go1.27.1 ([cdec422](https://github.com/one-man-wolf-pack/awarer/commit/cdec42284b563903a9fc239c4665ceec7aab9afd))


### Build System

* **deps:** Bump the go-dependencies group with 3 updates ([89f9ecb](https://github.com/one-man-wolf-pack/awarer/commit/89f9ecb029e315e58e082e54d2ab7b1ce0509d2f))
* **deps:** Bump vmactions/freebsd-vm in the actions group ([744bdb8](https://github.com/one-man-wolf-pack/awarer/commit/744bdb879bb42a4d6461cfa3dfda8ba89412d69f))
* update the pinned tool and action versions ([0882e05](https://github.com/one-man-wolf-pack/awarer/commit/0882e0506197b7e701970182e27ae4ac6ff28d16))

## [0.3.1](https://github.com/one-man-wolf-pack/awarer/compare/v0.3.0...v0.3.1) (2026-08-25)


### Bug Fixes

* **build:** let golangci-lint own staticcheck outright ([9b452f8](https://github.com/one-man-wolf-pack/awarer/commit/9b452f84440514fceb9f23d16caefe99524bc444))
* **build:** prefer the Go 1.27.0 toolchain ([789c6b9](https://github.com/one-man-wolf-pack/awarer/commit/789c6b94430dced952ad1c192d2505f180c6b20f))
* **ci:** state what the FreeBSD lane's local toolchain must satisfy ([87acca1](https://github.com/one-man-wolf-pack/awarer/commit/87acca19bc8000673e94365978230c951805debe))


### Dependencies

* update modernc.org/sqlite to v1.57.0 ([a89606b](https://github.com/one-man-wolf-pack/awarer/commit/a89606b1a235ad94df8e116972dc3f259c5ede5b))
* update the cpuid and modernc indirect requirements ([a5b09b3](https://github.com/one-man-wolf-pack/awarer/commit/a5b09b315109bc5f2a8970058034abf2c8f1965b))


### Documentation

* state the macOS support boundary each install path actually carries ([afd9901](https://github.com/one-man-wolf-pack/awarer/commit/afd9901408e67df9aa0d62e543b5654da31931d0))

## [0.3.0](https://github.com/one-man-wolf-pack/awarer/compare/v0.2.0...v0.3.0) (2026-08-16)


### Features

* **release:** build the Homebrew package from released source ([ff0d619](https://github.com/one-man-wolf-pack/awarer/commit/ff0d61921e8b0dd29ee5805ca009de1ea9b82a08))


### Bug Fixes

* **build:** require Go 1.26.6 ([be31bf6](https://github.com/one-man-wolf-pack/awarer/commit/be31bf65e22ca1abc5e32e8ae9df2b55e1fb3308))
* **ci:** separate Go floor from patched toolchain ([c1ebcec](https://github.com/one-man-wolf-pack/awarer/commit/c1ebcec3a4b9369f08579623b93c9a79b807eb40))

## [0.2.0](https://github.com/one-man-wolf-pack/awarer/compare/v0.1.3...v0.2.0) (2026-08-12)


### Features

* **run:** select effect roots by exact project-relative path ([9b3ea67](https://github.com/one-man-wolf-pack/awarer/commit/9b3ea67864644ae9ab8cf7602ff5024266a9fe78))

## [0.1.3](https://github.com/one-man-wolf-pack/awarer/compare/v0.1.2...v0.1.3) (2026-08-11)


### Bug Fixes

* **windows:** canonicalize followed paths consistently ([5cc2ef0](https://github.com/one-man-wolf-pack/awarer/commit/5cc2ef01799f611fb8bda9dc4370a45105df2abf))
* **worktreefs:** keep every followed hop accounted while canonicalizing ([ec250fa](https://github.com/one-man-wolf-pack/awarer/commit/ec250faa09126ab770257b8cea4c445dba58d23c))


### Performance Improvements

* **blake3hash:** reuse cleared copy scratch when hashing a reader ([cc78da1](https://github.com/one-man-wolf-pack/awarer/commit/cc78da1634451f98510665d6b50a68a188dc65e3))
* **blobstore:** verify an existing blob through the shared hashing scratch ([1387be3](https://github.com/one-man-wolf-pack/awarer/commit/1387be304c79e989106a86933bf8c5aa2edc639f))
* **checkpoint:** bound habitual checkpoint history windows ([85b57e5](https://github.com/one-man-wolf-pack/awarer/commit/85b57e58a34e245ee8f7b72c45d25f2a6ae6c958))
* **checkpoint:** retain content sources only where provenance cannot be rebuilt ([0737e6e](https://github.com/one-man-wolf-pack/awarer/commit/0737e6eab4fc56ca3ef8626a9f698504790464d1))
* **doctor:** bound the nested-marker scan's listings and frontier ([d95447b](https://github.com/one-man-wolf-pack/awarer/commit/d95447b26565150d8f7fca15ef7598f545a82aff))
* **doctor:** verify each unique checkpoint blob once per invocation ([107aabc](https://github.com/one-man-wolf-pack/awarer/commit/107aabc0c6c307b2acb5e8d67b2762819351f274))
* **worktreefs:** reuse effective ignore matchers across directories ([1620d1f](https://github.com/one-man-wolf-pack/awarer/commit/1620d1fcd4e38625f9a7b469dc2c3701bbb82af1))


### Documentation

* trim the followed-path fixture comments to their mandatory rationale ([846ae03](https://github.com/one-man-wolf-pack/awarer/commit/846ae03ac21c49ca0687ea8b743d234f6e683c0a))


### Code Refactoring

* **checkpoint:** give checkpoint history order one domain owner ([c3ed419](https://github.com/one-man-wolf-pack/awarer/commit/c3ed4191cdbadaf262fa64296b403eec4919d7db))
* **fsx:** give bounded directory streaming a descriptor-taking owner ([21115dd](https://github.com/one-man-wolf-pack/awarer/commit/21115ddf2a827d971423a27e5cf221376cb9b4f4))

## [0.1.2](https://github.com/one-man-wolf-pack/awarer/compare/v0.1.1...v0.1.2) (2026-08-08)


### Documentation

* **install:** explain macOS quarantine handling ([0d39cab](https://github.com/one-man-wolf-pack/awarer/commit/0d39cab834c1311cc1f3f349b2c3b9fb5e03e222))

## [0.1.1](https://github.com/one-man-wolf-pack/awarer/compare/v0.1.0...v0.1.1) (2026-08-08)


### Bug Fixes

* **stateprovider:** preserve the skipped count of a state comparison ([35dad98](https://github.com/one-man-wolf-pack/awarer/commit/35dad98e0cad8c8ddd6b4f99bddbfe8d549509cf))
* **stateprovider:** propagate marked internal faults instead of io-error ([1a76867](https://github.com/one-man-wolf-pack/awarer/commit/1a768678e033fe32da0d040c50280d76c87dfbc3))


### Documentation

* **install:** document the Homebrew cask and drop the ownership story ([094f84d](https://github.com/one-man-wolf-pack/awarer/commit/094f84dcbdbce4f988ee141f133d56aaee7c6ba5))
* **install:** stop denying that another distribution channel exists ([842fa8b](https://github.com/one-man-wolf-pack/awarer/commit/842fa8bc3e00aafdd6df91e6c726ec4411cbf614))
* remove the public maintainer runbooks and pin ledgers ([8f1d47b](https://github.com/one-man-wolf-pack/awarer/commit/8f1d47b917a9e0186d09fe1f230e09a317505b79))


### Tests

* **manifestsort:** remove the retained-heap ratio oracle ([21480b1](https://github.com/one-man-wolf-pack/awarer/commit/21480b1367082bb3af297358dde27634f136d6eb))
* **runevidence:** remove the heap sampler boundedness oracle ([23aac15](https://github.com/one-man-wolf-pack/awarer/commit/23aac15e930b2902aff5e1e515ad853f0b584a53))
* **stateprovider:** replace heap boundedness oracles with deterministic evidence ([4f2240e](https://github.com/one-man-wolf-pack/awarer/commit/4f2240e5822c16fa713254427c6258101aaf50fa))
* **fixtures:** make same-size rewrites visible to the scan ([59a5cca](https://github.com/one-man-wolf-pack/awarer/commit/59a5cca65b3b80d7c8e86ecf3686576d0b6e349b))
* **stress:** race gc against readers over a churned history ([07dbbf0](https://github.com/one-man-wolf-pack/awarer/commit/07dbbf052a1e53ca7a4d8371b8f8f20687ab3be1))


### Build System

* **deps:** Bump vmactions/freebsd-vm in the actions group ([ebf851e](https://github.com/one-man-wolf-pack/awarer/commit/ebf851ee5e6d6d41b5c12049043bb5461a628c58))
* **deps:** update the go dependency group ([eec0b7e](https://github.com/one-man-wolf-pack/awarer/commit/eec0b7ebddadcac3c43e744c7da93115e8d9b58f))
* **release:** publish a Homebrew cask from the release job ([db88186](https://github.com/one-man-wolf-pack/awarer/commit/db88186858e1994b27061944a747811e9f50dd36))
* **release:** strip the symbol table and DWARF from release binaries ([622182f](https://github.com/one-man-wolf-pack/awarer/commit/622182fb0401918afe71e64dcd78cc1e79ffaf36))

## 0.1.0 (2026-08-07)


### Features

* publish awa source baseline ([7947a5a](https://github.com/one-man-wolf-pack/awarer/commit/7947a5a7b050643671774a4ad66d85141098f70f))
