# git-feedback

`git-feedback` observes GitHub review feedback on a pull request — or the
conversation comments on an issue — commits complete inventories and changes,
and delivers replayable events to independent consumers. It works without a
clone, repository administration, a GitHub App, or a harness-specific runtime.
Install it on `PATH` to expose both `git-feedback` and `git feedback`.

An empty delivery inbox does not mean findings are triaged, threads are
resolved, fixes are correct, or a reviewer has finished.

## Install

### Homebrew (macOS)

```sh
brew install sdougbrown/tap/git-feedback
```

### mise (macOS and Linux)

```sh
mise use -g github:sdougbrown/git-feedback
```

### Install script (macOS and Linux)

Install the latest release binary (no Go toolchain required):

```sh
curl -fsSL https://raw.githubusercontent.com/sdougbrown/git-feedback/main/install.sh | bash
```

The script detects your platform, downloads the release archive from GitHub
Releases, and installs to `~/.local/bin` (override with `BINDIR=/path bash
install.sh`). When `gh` is on `PATH` and no `feedback` alias exists, it also
sets the `gh feedback` alias.

### Linux packages (`.deb` / `.rpm`)

Download `.deb` or `.rpm` packages from [GitHub Releases](https://github.com/sdougbrown/git-feedback/releases/latest).

### Build from source

Or build from source (requires Go 1.26 or later):

```sh
git clone https://github.com/sdougbrown/git-feedback
cd git-feedback
make build
mkdir -p ~/.local/bin
ln -sf "$(pwd)/bin/git-feedback" ~/.local/bin/git-feedback
```

`make build` writes the binary to `./bin/git-feedback`. The symlink exposes both
`git-feedback` and `git feedback` on `PATH`, so Git resolves the subcommand
form. Verify with `git-feedback --help`.

If you keep the clone in place, pull and rebuild with `git pull && make build`
to update the binary. `make install` is an alternative that runs
`go install ./cmd/git-feedback` and places `git-feedback` on your Go `bin`
directory — ensure that directory is on `PATH`.

## Invocation

Run the binary directly, or through Git's subcommand mechanism:

```sh
git-feedback <subcommand> [flags] <URL>
git feedback <subcommand> [flags] <URL>
```

Both forms are equivalent; `git feedback` is resolved by Git to the
`git-feedback` binary on `PATH`. Use `git-feedback --help` for usage (Git
intercepts `git feedback --help` before it reaches the tool). Harnesses and
agents can parse the interface instead: `git-feedback schema` prints the
commands, flags, exit codes, and envelope shape as one JSON document.

A `gh` alias adds a `gh feedback` form:

```sh
gh alias set feedback '!exec git-feedback "$@"'
```

The `"$@"` forwards every argument; without it `gh feedback` drops them. The
alias requires `git-feedback` on `PATH`. If a `feedback` alias already exists,
run `gh alias delete feedback` first; `--clobber` on `gh` 2.33.0 and later
replaces it in place. Unlike `git feedback --help`, `gh feedback --help`
reaches the tool.

```
git-feedback reconcile <URL> [--head <SHA>] [--account <LOGIN>] [--state-dir <DIR>] [--json]
git-feedback snapshot <URL> --snapshot <ID> --output <FILE> [--account <LOGIN>] [--state-dir <DIR>] [--json]
git-feedback inbox <URL> --consumer <NAME> [--account <LOGIN>] [--state-dir <DIR>] [--limit 50] [--after <CURSOR>] [--ids-only] [--include-self] [--skip-empty-reviews] [--json]
git-feedback ack <URL> --consumer <NAME> --event=<ID> [--event=<ID>...] [--events-from -] [--account <LOGIN>] [--state-dir <DIR>] [--json]
git-feedback show <URL> --event <ID> [--account <LOGIN>] [--state-dir <DIR>] [--json]
git-feedback wait <URL> --consumer <NAME> [--account <LOGIN>] [--state-dir <DIR>] [--timeout 30m] [--head <SHA>] [--limit 50] [--include-self] [--skip-empty-reviews] [--skip-head-changed] [--exit-on-events] [--json]
git-feedback baseline <URL> [--account <LOGIN>] [--state-dir <DIR>]
git-feedback watch <URL> --after <CURSOR> [--stop-on-events] [--timeout 30m] [--limit 50] [--include-self] [--skip-empty-reviews] [--skip-head-changed]
git-feedback store path [--state-dir <DIR>]
git-feedback store reset [--target <URL>] [--state-dir <DIR>]
git-feedback manifest cli-registry [--set ack-wait|cursor-watch] [--executable <NAME>]
git-feedback manifest feed [--executable <NAME>] [--debounce <DUR>]
```

Except for continuous `watch`, `feed`, and `manifest`, each command writes one JSON envelope to stdout (see
`docs/contract.md`). `--json` is accepted everywhere and is a no-op: output is
always JSON. Operational errors exit 1 and usage errors exit 2; both still print
the envelope. `wait --exit-on-events` opts into status-driven codes for process
monitors: `events` exits 3 and `head_changed` exits 4, while `timeout` stays 0.

`<URL>` is a GitHub.com pull request URL (`/pull/N`) or issue URL
(`/issues/N`); see "Issue targets" below.

## Commands

- `reconcile` — attempt one complete collection and return a compact summary,
  immutable snapshot ID, and scheduling/failure metadata. It contains no polling
  loop.
- `snapshot` — export one stored immutable snapshot to a private file. Returns
  its ID, path, counts, and digest. It never silently substitutes another
  snapshot ID.
- `inbox` — read unacknowledged events for one target and consumer. Reading
  acknowledges nothing.
- `ack` — acknowledge exactly the supplied event IDs for that consumer and
  target, transactionally and idempotently. Unknown or out-of-scope IDs reject
  the whole request. There is no acknowledge-all or acknowledge-latest
  operation.
- `show` — fetch one event's stored object content (the thread with its
  comments, the review with its state and body, or the top-level comment) as
  recorded in the event's snapshot. Local store access only: no authentication,
  no network, and it acknowledges nothing. The event record renders in
  `events`, so a show envelope can be piped into `ack --events-from -`. This
  lets a loop verify a review-body completion marker without dropping to the
  forge API.
- `wait` — bounded waiting. It owns polling only when used standalone; a
  controller uses `reconcile` and `inbox` instead.
- `baseline` — return the current stored snapshot and a watch cursor at the
  same observation boundary. Run `reconcile` first and check freshness before
  treating that snapshot as a current inventory.
- `watch` — follow observations after a watch cursor without a consumer or
  acknowledgements. By default it writes one JSON envelope per line until
  stopped; `--stop-on-events` returns after the first event batch. `--timeout`
  optionally bounds either mode. Each batch carries `next_cursor`; retain it
  after recording anything needed to resume. Reusing an older cursor replays
  observations, possibly including newer events. An error or timeout is a
  final envelope. A terminating signal stops the process.
- `store` — store lifecycle. `store path` prints the resolved store directory
  without opening it. `store reset` deletes the store (the database files in
  the state directory); with `--target <URL>` only that target's streams,
  snapshots, events, attempts, and acknowledgements are deleted, while other
  targets and host-scoped state survive. Reset is the documented remedy when
  the tool refuses a store (see "The store is a disposable cache" below).

## Issue targets

An issue URL is a target, not just a pull request URL. Pull requests and issues
share one number sequence per repository, so a target ID
(`<forge>:<host>:<repo>:<number>`) stays unique across both, and every
subcommand — `reconcile`, `snapshot`, `inbox`, `ack`, `show`, `wait`, `baseline`,
`watch`, `store reset --target` — works the same way.

- **Only conversation comments are collected.** An issue has no head, review
  threads, or reviews, so collection reads `/repos/{repo}/issues/{n}/comments`
  and skips the pulls, reviews, and review-threads calls. Comment events (and
  the target's own `initial_observation`) are the whole stream; there are no
  `thread`, `review`, or `head_changed` events. Issue state changes
  (closed/reopened) are not collected in this version.
- **Heads are null.** `observed_head` and `expected_head` are `null`,
  `reviewer_completion` stays `unknown`, and `status` never becomes
  `head_changed`.
- **Pull-request-only flags are accepted no-ops.** `--head`,
  `--skip-head-changed`, and `--skip-empty-reviews` have nothing to act on for
  an issue target — there is no head to pin and no review or head-change event
  to filter — so they are ignored rather than rejected. One command shape then
  works across a set of targets that mixes pull requests and issues, and the
  envelope shows the pin did not apply: `expected_head` stays `null`.
- **The self filter matters most.** Each agent posts as its human's account,
  so the default self filter is what stops it waking on its own comments.
  `--include-self` opts back in; the legacy `--exclude-self` spelling is
  accepted as a no-op.
- **`/issues/N` on a pull request number stays an issue target.** The URL
  decides the kind; such a target collects comments only. Use the
  `/pull/N` URL for full pull request collection (the number, and therefore
  the target ID, is the same either way). Switching the spelling on an
  existing stream is rejected; `store reset --target` re-baselines it.

A tracking issue is a natural home for a cross-repo contract: each side posts
with `gh issue comment`, then arms `git-feedback wait` on the issue URL to be
woken by the other side's reply. `git-feedback` stays read-only — posting is the
agent's job.

## The store is a disposable cache

The store exists only to deduplicate and replay feedback between runs; it is
not a production database and nothing depends on it surviving. Its default
location is `os.UserConfigDir()/git-feedback/state`, which resolves to:

- macOS: `~/Library/Application Support/git-feedback/state`
- Linux: `~/.config/git-feedback/state` (or `$XDG_CONFIG_HOME/git-feedback/state`)
- Windows: `%AppData%\git-feedback\state`

`git-feedback store path` prints the exact path for the current environment
(including any `--state-dir` override). Deleting the store is always safe, but
it has a cost: consumers lose their acknowledgements, so previously delivered
events may be delivered again, and the next collection is a new baseline —
every visible feedback object is re-emitted as `initial_observation`.

The store carries a data version alongside its SQL schema version. The data
version tracks the meaning of stored values — fingerprint inputs, author
normalization, and attribution rules — not just table layout. From v0.4.0 on,
`git-feedback` refuses to open a store whose data version is older than the
one it supports (stores written before data versioning count as version 1):
the refusal names the store path and the remedy — delete it, or run
`git-feedback store reset`. The tool never silently re-baselines an old store,
because reinterpreting old rows under new rules would fabricate events. The
same refusal, with the same remedy in the message, applies to a store written
by a newer release.

## Shared state and account scope

`--state-dir <DIR>` selects one shared SQLite store. The default is
`os.UserConfigDir()/git-feedback/state` (see the per-OS paths above). Separate
stores cannot deduplicate each
other.

Observations are partitioned by authenticated account and host. Different
accounts never silently combine private feedback in one target stream; each
`(target, account)` pair is its own stream. `--account <LOGIN>` selects an
account. Remote reconciliation otherwise verifies the active `gh` account. Local
commands infer an account only when exactly one stored account matches the
target; ambiguity is an error.

## Snapshot reading

`snapshot` reads one stored immutable snapshot and writes it to a private file
(mode 0600) with atomic no-replace semantics. Exported snapshots contain complete
bodies, sorted by object ID. The result envelope reports the snapshot ID, file
path, object counts, and a `sha256` digest of the exported bytes. A bounded
display never truncates the stored inventory.

## Inbox pagination

`inbox` returns unacknowledged events for the selected target and consumer,
ordered ascending, with `has_more` and `next_cursor`. `--limit` defaults to 50
(valid range 1–200). `--after <CURSOR>` continues a page sequence with a fixed
high-water mark; newer events remain pending for the next sequence. The cursor is
base64url of `{"t":"<Target.ID>","a":"<account>","c":"<consumer>","hw":<seq>,"after":<seq>}`
and is bound to the selected account, target, and consumer. A malformed or
cross-stream/cross-consumer cursor is a usage error (exit 2). A new consumer name
sees all history. With `--ids-only`, `events` contains plain event ID strings
instead of full records — handy for building `ack --event` arguments without
parsing the full envelope.

### Watch positions

Watch cursors and inbox page cursors are not interchangeable. A watch cursor
is bound to the target, account, and observation stream generation, and tracks
an ordered position independently of inbox acknowledgements. Resetting the
target or store invalidates its cursors; establish a new baseline and inspect
the snapshot before following it. Stop a running watch before a full store
reset, then establish a new baseline. A cursor does not record triage or guarantee
that a receiver handled streamed output. Copies or restored backups of a store
retain its stream identities and are not detected as resets.

Filtering affects output, not the stream position: once a cursor advances past
filtered events, replay an earlier cursor without those filters to see them.
`has_more` means the batch was limited; pass its `next_cursor` to read the
remainder. `--stop-on-events` exits 0 for both a batch and timeout; inspect
`status` to distinguish them. A timeout returns the latest emitted cursor, or
the input cursor if no batch was emitted. Continuous
watch emits a final timeout envelope when a timeout is supplied; its stdout is
newline-delimited JSON rather than one JSON document.

`inbox` and `wait` filter out events whose object author is the stream's own
account by default, so the account's own comments, reviews, and replies do not
compound the delivery. `--include-self` opts back in and delivers everything;
`--exclude-self` is accepted as a no-op for compatibility, because exclusion is
already the default, and prints a one-line deprecation notice on stderr.
Author-less and legacy events (no author) are always
delivered, and the store and
snapshot retention are unchanged — the filter applies only at delivery. Thread
revisions are attributed to the authors of what changed: when every added or
changed comment in the window is the account's own and nothing else changed but
the resolution state, the revision is attributed to the account and filtered
like the reply that caused it. A thread revision whose only change is the
account's own resolution state carries the thread author (a reviewer), so it is
not filtered — the payload does not say who resolved a thread; self-authored
content is what filters.

GitHub creates an empty `COMMENTED` review as a container for each inline reply.
By default those containers are delivered as content-free `review` events. Pass
`--skip-empty-reviews` to `inbox` or `wait` to skip them: a review is skipped
when its state is `COMMENTED` and its body is empty or whitespace-only, as
recorded in the event's snapshot. Reviews with decision states (`APPROVED`,
`CHANGES_REQUESTED`, `DISMISSED`) and review `not_observed` events always
deliver. The filter applies only at delivery — the store, snapshots, and event
rows are unchanged, and skipped events stay pending in the store, so a page
sequence run without the flag still delivers them.

Each head move emits a `head_changed` event for the target itself. `wait`
delivers it by default; pass `--skip-head-changed` to skip it at delivery, so
consumers that only want feedback events can keep a single event stream. The
filter applies only at delivery — skipped events stay pending in the store, so
a consumer running without the flag still receives them.

## Explicit acknowledgement

`ack` acknowledges exactly the event IDs you supply, for that consumer and
target, transactionally and idempotently. Supply IDs with comma-separated
`--event` values or `--events-from -`, which reads stdin as one ID per line, a
JSON array of ID strings or event records, or a full `inbox` or `wait` envelope
(each record contributes its `id`; `has_more: true` is a usage error — ack a
complete page). Piping `wait` or `inbox` output straight into `ack` needs no
`--ids-only` step. It is the only way an event stops
being pending for a consumer. **Acknowledgements are delivery receipts, not
triage dispositions**: acknowledging an event records that a consumer received
it. It does not record that a finding was triaged, a thread resolved, a fix is
correct, or a reviewer has finished.

## Deadlines

`wait` is bounded by `--timeout` (default 30m). It retries transient network,
5xx, and rate-limit outcomes until the deadline, then returns `timeout` with the
last attempt in `attempt`. It returns immediately on fatal errors (auth, not
found, account mismatch, unsupported host). A pinned-head mismatch is not
fatal: it returns `head_changed` with `expected_head` and `observed_head`, an
empty `events` array, and exit 0 (exit 4 with `--exit-on-events`). SIGINT
exits 130 and SIGTERM exits 143, with no stdout and no acknowledgements. There is
no resident service; stopping the waiting process stops network work. When `wait`
delivers or times out, it also writes a one-line status summary to stderr — for
example `git-feedback wait: status=events events=12 has_more=false` — so a monitor
command can show the outcome without parsing the envelope.

## Read-only guarantees

`git-feedback` uses user-authenticated read-only GitHub APIs. It makes no remote
mutations: it does not create a PR, comment, review, resolution, subscription, or
review request. Any non-GET REST method is rejected by the transport, and GraphQL
is limited to read queries. `gh` is a credential helper only. Secrets never
appear in stdout, stderr, the database, or snapshot exports.

## cli-registry integration

`git-feedback manifest cli-registry` prints the canonical CLI-registry
manifest as JSON, and `git-feedback manifest feed` prints the feed manifest.
A host loads the output on demand instead of keeping a static copy, and
`cli_registry`/`feeds` settings that accept commands (poo `commands:`,
`cli-registry` `LoadSources`) consume the output directly:

```yaml
cli_registry:
  commands:
    - [git-feedback, manifest, cli-registry]
feeds:
  commands:
    - [git-feedback, manifest, feed]
```

`--set` selects a tool subset instead of the full set. The subsets follow the
two consumption loops: `ack-wait` registers `reconcile`, `inbox`, and `ack`
(the controller reads unacknowledged events and acknowledges after handling),
and `cursor-watch` registers `reconcile`, `baseline`, and `watch` (the
monitor follows a watch cursor and takes one bounded batch at a time).
`reconcile` is in both because both modes collect on their own cadence;
without `--set` the full set renders, which also includes `snapshot`.
`--executable` bakes a different command head for wrapped installs.

`examples/cli-registry/git-feedback.json` registers `reconcile`, `snapshot`,
`inbox`, `ack`, `baseline`, and a bounded one-shot `watch` (not `wait` or
continuous watch); it is the rendered full set, generated by `make examples`
— edit the renderer in `internal/manifest`, not the file. See
`docs/contract.md` for the
controller and monitor modes, the monitor loop idiom, and the rationale for
excluding `wait`. `examples/watch-loop.sh` is a ready-made wrapper that runs
`wait`, acknowledges the delivered event IDs, and respawns until interrupted —
suited to harness-external loops; an agent loop should instead ack only after
it has handled each batch (see `examples/skill/SKILL.md`).

The manifest declares an explicit `env` of `{"HOME": "env:HOME", "PATH":
"env:PATH"}`. On a machine where `gh` reads a non-default config location or a
specific token, forward that variable by adding it to the tool's `env` (for
example `GH_CONFIG_DIR` or `XDG_CONFIG_HOME`, or a selected token variable). Do
not require optional variables that may be unset; the registry treats a missing
`env:NAME` as a load error. When integrating callers with different config
environments, use an explicit `--state-dir` so each caller selects its own store.

## Agent skill example

`examples/skill/` is a ready-made agent skill with a recipes reference. For
v0.8.0 and later, it uses `reconcile` and `baseline` to inspect current feedback,
then a watch cursor to follow changes. For older versions or selective
acknowledgements, it retains the `inbox`, `ack`, and `wait` workflow. The core
guidance is harness-agnostic; the frontmatter and `$ARGUMENTS` invocation follow
Claude Code conventions, so other harnesses need that invocation line adapted.
Copy the directory into your harness's skill directory and adapt it to your
own conventions.

## Registry smoke test

`make registry-test` runs the cli-registry smoke gate (`integration/registry_test.go`),
exercising the shipped manifest through the reference `cli-registry` binary. It is
kept out of `make verify` because it depends on an external repo. Run it when you
change the manifest or want to confirm the registry integration end-to-end. It
builds `cli-registry` from `~/Code/cli-registry` when `CLI_REGISTRY_BIN` is unset;
set `CLI_REGISTRY_BIN` to use a prebuilt binary instead.
