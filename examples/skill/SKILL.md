---
name: git-feedback
description: "Operate the git-feedback CLI to collect PR or issue feedback, read changes since the last pass, and watch for new activity. Use when a task needs PR review threads, reviews, or comments; when watching a PR or issue; or when the user says 'check for new feedback', 'watch this PR', 'what changed on the PR', or mentions git-feedback. git-feedback is read-only toward GitHub: it does not post replies or resolve threads."
argument-hint: '[PR or issue URL]'
compatibility: "Requires git-feedback 0.5.0 or later on PATH and an authenticated gh. Falls back to the forge API (gh pr view / gh api) when unavailable."
---

$ARGUMENTS: a PR or issue URL.

`git-feedback` collects a PR's review threads, reviews, and top-level comments
— or an issue's conversation comments — into immutable snapshots and delivers
per-object change events. It is read-only toward GitHub.
Machine contract:
`docs/contract.md` in the git-feedback repository; read it only when an
envelope field below is not enough.

## Version gate

Check `git-feedback --version` and select one path:

- **0.9.0 or later:** the cursor path below, plus harness feeds (`feed`) for
  long-lived watching.
- **0.8.0 or later:** use the cursor path below. The inbox/ack path remains
  available when a consumer needs selective or out-of-order acknowledgements.
- **0.5.0 through 0.7.x:** use the legacy inbox/ack path below. The optional
  `wait --exit-on-events` flag requires 0.7.0 or later.
- **Non-semver build** (for example `git-feedback dev`): inspect
  `git-feedback schema`. Use the cursor path only if both `baseline` and
  `watch` are listed; otherwise use the legacy path if it is available.
- **Older, unavailable, or unwritable store:** fetch the complete inventory
  through the forge API. Paginate review threads and each thread's nested
  comments, reviews, and top-level comments; `gh pr view` alone is not a
  complete thread inventory. Keep the same triage-before-reply discipline.

Help exists at the top level (`git-feedback --help`) and on the `store`
command (`git-feedback store --help`). Git intercepts `git feedback --help`.

## Cursor path: 0.8.0 and later

The cursor is a position in the observation stream, not a delivery receipt or
triage decision. Keep a durable cursor for each target and independent reader;
do not share one mutable position between a watcher and a pass. Watch cursors
are not inbox pagination cursors. A reset invalidates the cursor; stop any
running watch, collect and inspect a new baseline, and resume from its cursor.
Use the same `--state-dir` throughout. When more than one account is stored,
pass the baseline's `account` to local commands such as `snapshot` and `show`.

Issue targets work the same way. An `/issues/N` URL collects conversation
comments only: `observed_head` is always null, `head_changed` events never
appear, and `--skip-head-changed` and `--skip-empty-reviews` have nothing to
act on. They are accepted and ignored. The default self filter keeps your own
comments from producing events.

### First pass: establish the baseline

1. Run `git-feedback reconcile <URL>` and inspect `status`. For `updated` or
   `unchanged`, continue. For `deferred`, continue only with a complete,
   non-stale snapshot; otherwise retry at `attempt.next_due`. For `busy` or
   `head_changed`, retry. On `error`, report the error; do not assume a partial
   collection is complete.
2. Run `git-feedback baseline <URL> > <WORK_DIR>/baseline.json`. Check
   `status: ok`, `snapshot.complete: true`, and `freshness.stale: false`.
   If baseline reports `busy`, retry it. Its snapshot ID and `next_cursor`
   are the matching boundary, even if a concurrent collection changed the
   snapshot after `reconcile`.
3. Export the baseline's `snapshot.id` with `git-feedback snapshot <URL>
   --snapshot <ID> --output <WORK_DIR>/snapshot-<ID>.json`. The output file
   must not already exist. Inspect the current threads, reviews, and comments;
   record findings, dispositions, and deferred work in your ledger. Reuse prior
   decisions to avoid duplicate responses. The snapshot includes self-authored
   objects, unlike filtered event delivery.
4. Only after recording that work, persist the baseline's `next_cursor` in
   durable reader state. Losing it before then is safe: repeat the baseline and
   inspect it again. Do not treat a new baseline as a way to skip unhandled
   prior events. A baseline is current state, not a complete historical audit;
   use the legacy inbox if previously stored events are needed.

   For a file-backed reader, write the cursor to a temporary file and rename it
   over `<WORK_DIR>/cursor` after the work is durable:

   ```bash
   jq -er '.next_cursor | select(type == "string" and length > 0)' <WORK_DIR>/baseline.json > <WORK_DIR>/cursor.new && mv <WORK_DIR>/cursor.new <WORK_DIR>/cursor
   ```

### Subsequent passes and watching

Run a bounded one-shot watch using the saved cursor:

```bash
git-feedback watch <URL> --after "$(cat <WORK_DIR>/cursor)" --stop-on-events --timeout 30s --limit 200 --skip-empty-reviews > <WORK_DIR>/watch.json
```

For a background watcher, choose an appropriate longer timeout, such as
`30m`, and arrange for the harness to deliver the resulting envelope. A
one-shot watch exits after one batch or the timeout; arm another only while
monitoring is still needed. A harness that can inspect only process exit codes
cannot distinguish a batch from a timeout: both exit 0. Use the legacy
`wait --exit-on-events` path for that harness instead.

On 0.9.0 or later, a harness that runs long-lived processes (poo command
feeds, Claude Code's Monitor tool) uses `git-feedback feed <URL>` instead of
repeated watches. See "Harness feeds" below.

| `status` | Action |
|---|---|
| `events` | Inspect every event. Use `show --event <ID>` for its object as recorded in that event's snapshot; `not_observed` and target events have no object. Recheck fixes when the head changes. Record actual findings and deferred work before saving `next_cursor`. |
| `timeout` | No deliverable event arrived in the window. Retain the returned `next_cursor`; it is the input cursor when no batch was emitted. Re-arm only if monitoring is still needed. |
| `error` | Report `error.code` and `error.message`. For an invalid cursor after a reset, establish and inspect a new baseline. Do not advance on an error. |

When `has_more` is true, handle the batch and continue from its `next_cursor`;
repeat until caught up. Each batch has a cursor, including the last one. Keep
the previous cursor until the batch's work is durable: replay is expected if a
process stops before advancing, and event IDs identify observations across
replays. A saved cursor does not prove that a response was posted or a finding
was resolved. After handling a batch, replace the cursor using the same
temporary-file and rename steps above, reading `next_cursor` from `watch.json`.

Filters affect output, not position. Advancing past filtered events means they
will not appear from that later cursor; replay an earlier cursor to see them.
The default excludes self-authored events; `--include-self` includes them.
`--skip-head-changed` suppresses head-only wakeups but also advances past those
events. Use it only when another part of the workflow tracks head movement.
CI checks are separate from feedback: use the repository's CI watch as well.

After replies or resolutions, reconcile again. Accept a closing collection only
when `attempt.at` is later than the last mutation; a `deferred` result is not
sufficient. Inspect the closing snapshot for unresolved findings and process
new events from the saved cursor before claiming coverage. Do not replace that
cursor with a fresh baseline cursor without inspecting the intervening events.

## Harness feeds: 0.9.0 and later

To stay on a target until feedback lands, run `git-feedback feed <URL>` under
the harness instead of re-arming watches. The CLI stores the feed's position
per target and account. It advances that position after each delivery and
resumes from it on restart.

Each delivered batch is one stdout line, `{"text": "..."}`. The text gives the
event count, then up to 10 event lines with each event's ID, kind, author, and
object URL. A larger batch ends with `… and N more`, which names no IDs. The
`--debounce` window (default 2s) coalesces a burst into one line.

Rules for every harness:

- **One feed per target.** Two feeds on the same target and account each
  deliver every event, and whichever writes last sets the restart position.
- **Do not use `--after` for a live feed.** `--after` replays from an explicit
  cursor without saving the position. Feed messages carry no cursor, so a
  restarted feed cannot resume.
- **Reconcile, arm the feed, then run the first pass.** On a target never
  collected, the feed exits 1 with `no initialized stream … run reconcile
  first`. The first feed run starts at the stream's newest event and skips
  earlier ones. Run the cursor path's first pass after the feed starts, so its
  snapshot covers everything the feed skipped. Event IDs identify overlap.
- **The feed's position is not an ack.** There is nothing to acknowledge and no
  cursor file to keep. Handle a delivery as a pass read: `show --event <ID>`
  for each listed event, record findings, then act.
- **`… and N more` means the feed already advanced past unlisted events.** No
  restart delivers them again. Reconcile and export a new snapshot (the cursor
  path's first pass) to read the current state.

### poo command feeds

[poo](https://poo.douggo.com) is an agent harness that runs command feeds
beside a session. `examples/poo/` ships a feed manifest and setup notes.
Subscribe with the target URL as the scope; poo restarts the feed with backoff
if it exits. The manifest passes `--include-self`, so the agent's own comments
reach the feed. The subscription's sender-aware filter then decides which
messages to drop.

### Claude Code Monitor

The Monitor tool turns each stdout line of a command into a notification. It
kills the command after at most 30 minutes. Arm it with the bare feed command
and a 30-minute `timeout_ms`:

```bash
git-feedback feed <URL> --timeout 29m --skip-empty-reviews --skip-head-changed 2>&1
```

- `--timeout 29m` ends the feed just before Monitor's cap. When the feed reaches
  its own deadline, it delivers any batch still in its debounce window and then
  exits 0. If Monitor kills the feed first, the batch is not lost. The feed
  saves its position only after writing a line, so the next run delivers the
  batch again. Event IDs identify the repeat.
- `2>&1` is required. A fatal error goes to stderr and leaves stdout empty, and
  only stdout lines notify.
- Do not pipe the output. A pipeline's exit status is its last command's, so
  `| jq -r .text` hides the feed's exit code.
- Leave `--include-self` off. Monitor has no sender-aware filter, so the CLI's
  default self filter is the one you want.
- `--skip-head-changed` keeps your own pushes from waking you, but a reviewer's
  push without a comment also stays silent. Drop the flag when nothing else in
  the workflow tracks head movement.
- While monitoring is still needed, re-arm with the same command when the
  monitor expires or the feed exits 0. On a nonzero exit, read the error line.
  Stop on auth, not-found, or account-mismatch errors.
- Each re-arm costs a turn every 30 minutes, even when nothing arrived.

## Legacy inbox/ack path: 0.5.0 through 0.7.x

The following rules and recipes also apply when a newer caller explicitly
chooses selective acknowledgements instead of the cursor path.

### Rules

- **The store never refreshes itself.** Every pass and every watch cycle starts
  with `reconcile` or `wait`. A loop that only calls `inbox` sees nothing new.
- **Ack is a delivery receipt, not a triage decision.** Ack an event only after
  your ledger records it. Never ack a batch nobody read.
- **Ack complete pages.** If `inbox` returns `has_more: true`, page with
  `--after <next_cursor>` until it is `false`, then ack (step 6). `ack` rejects
  an envelope with `has_more: true`.
- **Pipe envelopes straight into `ack`.** `--events-from -` accepts a full
  `inbox`/`wait` envelope, event records, or bare IDs.
- **Key on `status`, not the exit code.** Every one-shot subcommand prints one
  JSON envelope; continuous `watch` prints one envelope per line.
- **Self-filter is on by default.** Your own comments, reviews, and replies are
  not delivered. `--include-self` turns the filter *off* (delivers everything).
  Your own thread resolutions still arrive as a `revision:thread` authored by
  the reviewer.
- Pass `--skip-empty-reviews` to `inbox` and `wait`. GitHub creates an empty
  `COMMENTED` review for every inline reply; they carry no content.
- **Issue targets work the same way.** An `/issues/N` URL collects that issue's
  conversation comments instead of review threads: `observed_head` is `null`,
  and `--head`, `--skip-head-changed`, and `--skip-empty-reviews` are inert
  (accepted and ignored). Use one to watch a tracking issue where the other
  side answers with `gh issue comment` — the default self filter keeps your own
  comments from waking you.

### Consumer names

A consumer is a named read position, scoped per PR. Names must match
`^[A-Za-z0-9._-]{1,64}$`. A new name sees the full stored event history —
baseline `initial_observation` events plus any `revision`/`not_observed`
events recorded before the consumer existed.

- Use one consumer per role that does passes (for example one for the triage
  pass, one for the fix-verification pass).
- Use one consumer per campaign for a watcher (for example `<campaign>-watch`).
- A watcher and the pass that handles its batches use different consumers, so
  the pass's acks never hide an edge from the watcher.

### Pass shape: read only what changed

1. **Collect.** `git-feedback reconcile <PR_URL> > <LEDGER_DIR>/reconcile.json`

   | `status` | Action |
   |---|---|
   | `updated`, `unchanged` | Use `snapshot.id`. |
   | `deferred` | Not due yet. If `snapshot` is non-null and `freshness.stale` is `false`, use `snapshot.id`; otherwise reconcile again at `attempt.next_due`. |
   | `busy`, `head_changed` | Reconcile again. `head_changed` means the head moved mid-collection. |
   | `error` | Pass incomplete. Report `error.code` and `error.message`. `store_data_older` / `store_newer`: the whole store is refused. Run `git-feedback store reset` (unscoped) and reconcile again. Every consumer on every PR re-baselines, including any armed watcher. |

   A snapshot with `complete: false` or `null` is not an inventory.

2. **Read the delta.** `git-feedback inbox <PR_URL> --consumer <NAME>
   --skip-empty-reviews --limit 200 > <LEDGER_DIR>/inbox-<SNAPSHOT_ID>.json`,
   paging with `--after` while `has_more` is `true`, writing page N to
   `inbox-<SNAPSHOT_ID>-N.json`.

3. **Export and extract.** Export the snapshot to a new file; `snapshot`
   refuses to overwrite an existing one. Then pull only the objects the events
   name, using `references/recipes.md`. Do not read the whole export into
   context.

   ```bash
   git-feedback snapshot <PR_URL> --snapshot <SNAPSHOT_ID> --output <LEDGER_DIR>/snapshot-<SNAPSHOT_ID>.json
   ```

   Event `object_id` equals `threads[].id`, `reviews[].id`, or `comments[].id`
   in the export. To read one event's object without a full export — typically
   verifying a review-body completion marker — `git-feedback show <PR_URL>
   --event <ID>` returns it from the local store: no network, acknowledges
   nothing, and works after ack.

4. **Build the worklist** from the extracted objects plus the ledger's
   still-open items. On the first pass for a consumer, the inbox names
   everything, so the extraction is the full inventory.

5. **Classify events before acking.**
   - A `head_changed` target event (no author) is head movement. Record the new
     head in the ledger, because fixes need re-verification on the new tip.
     Then ack it.
   - Thread, review, and comment events are feedback. Ack them only after the
     ledger records a disposition or an explicit `untriaged` entry.

6. **Ack** the delta: `git-feedback ack <PR_URL> --consumer <NAME>
   --events-from - < <LEDGER_DIR>/inbox-<SNAPSHOT_ID>.json`. When the delta
   spanned several pages, every page but the last has `has_more: true`, so
   merge the events first: `jq -s '[.[].events[]]' <LEDGER_DIR>/inbox-<SNAPSHOT_ID>*.json
   | git-feedback ack ... --events-from -`.

7. **Close the pass** after your replies and resolutions:
   1. Reconcile again. Accept `updated`/`unchanged` only when `attempt.at` is
      later than your last mutation; a `deferred` result is never acceptable
      for pass close — reconcile again at `attempt.next_due`.
   2. Export that snapshot.
   3. Run the coverage check in `references/recipes.md` against it. Unresolved
      threads the ledger lacks go back to triage. The check is a jq diff, not a
      re-read.

Record `snapshot.id`, `observed_head`, and `attempt.at` in the ledger as
the fetch identity. (`observed_head` is the reconcile envelope's top-level
field; the export file's top-level `head` matches it.)

### Watch shape: block until feedback changes

Run one bounded `wait` as a background process that re-invokes the agent when
it exits (a background shell task, a monitor, or a scheduler-provided respawn):

```bash
git-feedback wait <PR_URL> --consumer <WATCH_CONSUMER> --timeout 30m --skip-empty-reviews --skip-head-changed
```

| `status` | Action |
|---|---|
| `timeout` | Normal. Arm the next `wait`. |
| `events` | The inventory changed. Record the batch, act (run a pass with the pass consumer), ack the batch, re-arm. |
| `head_changed` | Only with `--head <SHA>`: the pinned head moved. Re-pin or drop the pin, re-arm. |
| `error` | Report it. Do not re-arm on auth, not-found, or account-mismatch errors. |

- **Read the outcome from the exit status when the harness cannot read the
  envelope** (0.7.0+). Add `--exit-on-events` and `wait` exits 3 on `events`,
  4 on `head_changed`, and 0 on `timeout`; errors keep 1 (operational) and 2
  (usage), and signals keep 130/143. That is the whole signalling contract —
  do not build a wrapper that greps the envelope to decide whether to notify.
  The envelope stays authoritative for content, and the flag must not be used
  where any nonzero exit reads as a failure (a poll-mode watcher, `set -e`,
  CI): a delivered batch is a normal outcome, not a crash.
- `--skip-head-changed` drops all `head_changed` events at delivery, so pushes
  — yours or a reviewer's — do not wake the watcher on head movement alone;
  feedback events always deliver. The events stay pending for a reader without
  the flag.
- A new watcher consumer's first `wait` returns at once with the stored
  baseline, possibly alongside pre-existing `revision` and `not_observed`
  events; record any findings they contain before acking. Arm again after
  acking — the watcher is armed only when a `wait` blocks.
- An `events` batch means "inventory changed", not "a reviewer finished".
  `reviewer_completion` is always `unknown`; use the reviewer's own completion
  signal. `show` reads a review's stored body from the local store, so a
  completion marker in a review body can be verified without the forge API.
- Do not run `reconcile` by hand while a `wait` is armed; a manual cycle never
  destroys events — only `ack` retires them — but it duplicates processing and
  advances the shared `next_due`, deferring the watcher's next collection.
- Do not use the repo's `examples/watch-loop.sh` in agent loops. It acks on
  delivery, before anything handles the batch.

## Store

`git-feedback store path` prints the store location.
`store reset [--target <URL>]` deletes it, wholly or for one PR. Reset costs
acknowledgements: the next collection re-emits everything as
`initial_observation`. Use `--state-dir <DIR>` for experiments so they do not
touch the live store or a running watcher's edge.
