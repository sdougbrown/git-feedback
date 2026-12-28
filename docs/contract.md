# git-feedback contract

This document reproduces the Result contract and the event/cursor definitions
verbatim from the implementation plan, and shows the two supported integration
modes side by side. It is the reference for harnesses that drive
`git-feedback` without a resident service.

## Result contract

Every subcommand except continuous `watch`, `feed`, and `filter` writes exactly one JSON value to stdout. Continuous `watch` writes one envelope per line; `feed` writes feed-protocol records (see "Feed command"). `filter` writes zero or one feed record (see "Filter command"). The other exceptions, all
plain JSON or text on stdout with exit 0: `--help` — on the top level (or
`help`), on the store command, and on every subcommand (`reconcile --help`,
`wait --help`, `store reset --help`, …); the root `--version` flag; the
`schema` command, which prints the machine-readable interface contract
(`git-feedback/cli-schema/v1`) instead of an envelope. Shell completion is a
second, narrower exception: the visible `completion` command is disabled, but
the hidden `__complete`/`__completeNoDesc` protocol writes plain completion
lines to stdout and exits 0. Go types live in
`internal/cli/result.go`.

```json
{
  "schema": "git-feedback/v1",
  "command": "reconcile|snapshot|inbox|show|ack|wait|baseline|watch|feed|store",
  "status": "updated|unchanged|deferred|busy|head_changed|ok|events|timeout|error",
  "target": {"id": "", "url": "", "forge": "", "host": "", "repo": "", "number": 0},
  "account": "<login>|null",
  "observed_head": "<sha>|null",
  "expected_head": "<sha>|null",
  "snapshot": {"id": "", "collected_start": "", "collected_end": "", "complete": true, "object_counts": {"thread": 0, "review": 0, "comment": 0}},
  "attempt": {"at": "", "ok": true, "complete": true, "error_code": null, "next_due": "<rfc3339>"},
  "freshness": {"snapshot_observed_at": "", "stale": false},
  "reviewer_completion": "unknown",
  "events": [],
  "has_more": false,
  "next_cursor": null,
  "export": {"path": "", "digest": "", "counts": {}},
  "store": {"path": "", "target": null, "removed": false},
  "object": null,
  "error": null
}
```

- `reconcile` returns `updated`, `unchanged`, `deferred`, `busy`, or `head_changed`. `snapshot`, `inbox`, `show`, `ack`, and `store path` return `ok`. `store reset` returns `updated` when store content was removed and `unchanged` otherwise. `wait` returns `events`, `timeout`, or `head_changed`; `head_changed` ends the wait when the consumer pinned a head that no longer matches the observed head. All of these exit 0, except for the opt-in `wait --exit-on-events` convention above.
- `error` is `{"code": "", "message": "", "retryable": false}` with `status: "error"`. Operational errors exit 1; usage errors exit 2. Both still print the envelope.
- Exit status by command and status, for `wait --exit-on-events`: `events` exits 3, `head_changed` exits 4, and `timeout`, every other status, and any `wait` without the flag exit 0. Errors and signals are unchanged (1, 2, 130, 143) and win over these codes. The envelope remains authoritative: the code only says which outcome ended the process.
- `snapshot` may be null when no complete snapshot exists. `attempt` is nullable and reports the latest attempt separately from `snapshot.complete`. Deferred admission or failed refresh must never report a successful current attempt just because cached state exists.
- `freshness.snapshot_observed_at` is the last successful complete observation for the returned snapshot, including unchanged collections. Set `stale` after the collection interval elapses or a subsequent refresh fails/drifts. Immutable snapshot collection timestamps remain unchanged.
- `reviewer_completion` is always `"unknown"` in v1. `TestEnvelopeFields` asserts its presence on every command.
- Diagnostics go to stderr. Secrets never appear in either stream.
- Registry callers inspect `status`, not exit 0, as a readiness gate.

## Events

- Event kinds: `initial_observation`, `revision`, `not_observed`, `head_changed`. A feedback object reappearing after `not_observed` gets a new `revision`. `head_changed` applies to pull request targets only; issue targets have no head (see "Issue targets").
- Event fields: `id, kind, object_kind, object_id, revision, url, snapshot_id, observed_at, author`; head events also carry `head_before` and `head_after`. `author` is the object's authoring login and appears only when non-empty (author-less and synthetic target events omit it). Counters are per `(stream_id, object_kind, object_id)`, starting at 1 and increasing for every observed occurrence, including disappearance/reappearance.
- Delivery-time self filter: events whose object author equals the stream's verified account are excluded from `inbox` and `wait` delivery by default; `--include-self` opts back in. The legacy `--exclude-self` spelling is accepted as a no-op, since exclusion is already the default, and reports a deprecation notice on stderr. Author-less and legacy rows (no author) are always delivered, and store/snapshot retention are unchanged — the filter applies only at delivery.
- Thread revision attribution: a `revision:thread` event is attributed to the authors of what changed. When every added or changed comment in the window is authored by the account, no comment was removed, and only the resolution state changed otherwise, the event's `author` is rewritten to the account so the delivery filter also applies to self-authored replies. Otherwise the event carries the thread root author. Known limitation: a thread revision whose only change is the account's own resolution state carries the thread author (a reviewer), so it is NOT filtered — the payload does not say who resolved a thread; self-authored content (own comments, own reviews, own replies) is what filters.
- Author spellings match the REST API exactly: thread and thread-comment authors come from GraphQL, reviews and top-level comments from REST, and GitHub App logins are spelled `name[bot]` on both sides. GraphQL omits the suffix, so it is restored from `author.__typename`. Upgrade note: `author` is part of an object's fingerprint, so the first collection after upgrading emits one `revision` for each bot-authored thread whose stored fingerprint predates this spelling.
- Delivery-time empty-review filter: with `--skip-empty-reviews`, a review event is skipped when the review, as recorded in the event's snapshot body, has state `COMMENTED` and an empty or whitespace-only body (GitHub creates such a container for each inline reply). Decision states (`APPROVED`, `CHANGES_REQUESTED`, `DISMISSED`) and events whose review is absent from the snapshot body (`not_observed`) always deliver. Skipped events stay pending; the store is unchanged.
- Delivery-time head-change filter: with `--skip-head-changed` on `wait`, a pending event with kind `head_changed` and object kind `target` is skipped at delivery. Feedback events always deliver. Skipped events stay pending; the store is unchanged, so a flagless consumer receives them later.
- Event `url` is the object's own URL (thread root comment, review, or comment), falling back to the target's URL (pull request or issue) when the object carries none; target events always carry the target URL.
- Event ID is `e<seq>` where `seq` is `INTEGER PRIMARY KEY AUTOINCREMENT` on `events`. IDs are opaque to callers and never content hashes.
- `show <URL> --event <ID>` fetches one event's stored object content read-only: the event record renders in `events` (so a show envelope pipes into `ack --events-from -`) and the object as recorded in the event's snapshot renders in `object` — the thread with its comments, the review with its state and body, or the top-level comment. It is local store access only: no authentication, no network, and it acknowledges nothing. `object` is null for target (head) events and when the object is absent from the event's snapshot body (always so for `not_observed`); a reappearance `revision` event's snapshot contains the object, so it shows the reapplied content. The store retains its full history, so `show` works after ack; consumers can verify review-body completion markers without dropping to the forge API.
- Initial publication emits a target `initial_observation` containing the head. A subsequent complete stable-head collection emits a target `head_changed` event when the head differs, even with identical feedback. Commit it with the new snapshot so lost output remains replayable. Head drift during collection and pinned-head mismatches instead persist incomplete-attempt metadata; they do not publish mixed-head snapshots. An issue target's initial observation carries no head.

## Issue targets

A `<URL>` positional is a GitHub.com pull request URL (`/pull/N`) or an issue
URL (`/issues/N`). Pull requests and issues share one number sequence per
repository, so `<forge>:<host>:<repo>:<number>` stays unique: a number names
exactly one target. Everything else — the store, streams, cursors, events,
acknowledgements, `store reset --target`, and the delivery filters — works
identically for both target kinds.

- **Collection of an issue target reads only conversation comments.** The
  comment call is the same `/repos/{repo}/issues/{n}/comments` a pull request's
  top-level comments use, so it carries over unchanged. The pulls, reviews, and
  review-threads calls are skipped: an issue has no head, threads, or reviews.
- **Event kinds on an issue target.** The collected objects are comments only,
  so a stream carries target `initial_observation` events and comment
  `initial_observation`/`revision`/`not_observed` events. There are no `thread`,
  `review`, or `head_changed` events. Issue state changes (closed/reopened) are
  not collected in this version: that costs one extra request per cycle plus
  a new snapshot field and event kind, so it is deliberately out of scope.
- **Envelope.** `observed_head` and `expected_head` are always `null` for an
  issue target, and `reviewer_completion` stays `"unknown"`. The stored
  snapshot's head is empty (the export object's `head` field) and
  `status` never becomes `head_changed`. An exported snapshot
  (`snapshot` command) adds `"kind": "issue"` to its target object; pull
  request exports are byte-identical to before.
- **Pull-request-only options are accepted no-ops.** `--head`,
  `--skip-head-changed`, and `--skip-empty-reviews` have nothing to act on for
  an issue target: no head exists to pin or compare, and no `head_changed` or
  `review` events are ever emitted. They are accepted and ignored rather than
  rejected, so one command shape works across a target set that mixes pull
  requests and issues. The envelope makes the pin's absence visible:
  `expected_head` stays `null` even when `--head` was passed. A usage error
  is also defensible, but it forces every caller to branch on the target kind
  to keep its flags valid.
- **The self filter matters most here.** Each agent typically posts as its
  human's account, so the default self filter (see "Delivery-time self
  filter") is what stops an agent waking on its own comments. `--include-self`
  opts back in.
- **An `/issues/N` URL that names a pull request stays an issue target.** The
  URL spelling decides the target kind; classifying it costs an extra
  request, and GitHub's redirect only applies to the HTML page, not the API.
  Such a target collects comments only. Use the `/pull/N` URL for full pull
  request collection — the number, and therefore the target ID, is the same
  either way. Switching the spelling on an existing stream is rejected as
  a usage error (exit 2) naming the stored kind; `store reset --target`
  re-baselines the stream under the other kind.

## Watch position

`baseline` reads a stored snapshot and its matching watch cursor without a
network request. Reconcile first; the baseline reports the stored freshness.
The cursor is opaque and bound to target, account, and stream generation. A
target or full-store reset invalidates it. A restored database copy retains its
generation and is not recognized as a reset.

`watch --after <cursor>` reads ordered events without consulting or changing
consumer acknowledgements. Each `events` envelope carries a `next_cursor`,
including the last page; `has_more` indicates a limit-bound batch. Filters
change output only: a position can advance past filtered events. Replay an
earlier cursor to see them under different filters. Reusing a cursor can return
additional events, but cannot skip events after it.

Continuous watch writes newline-delimited envelopes until stopped or timed
out. `--stop-on-events` returns one envelope after the first event batch;
`--timeout` bounds the invocation when supplied. A timeout returns the latest
emitted cursor, or the input cursor if no batch was emitted. Errors retain the standard envelope and exit code; a terminating
signal stops the process. Cursor progress is not a delivery receipt or triage
state. Retain the cursor only after preserving any work required to resume.

## Feed command

`feed <URL>` is a long-running stream command for harness feed integrations
(poo command feeds in particular). It reconciles the target on the shared
engine cadence — the same store, rate gates, and schedule as `wait` — and
writes one JSON object per delivered batch to stdout:

```json
{"text": "git-feedback: 1 new feedback event(s) on https://github.com/owner/name/pull/7\ne4 revision thread by rev https://github.com/owner/name/pull/7"}
```

- **`--data` includes feedback for a decision model.** By default the record
  contains only `text`. Add `--data` to the feed command to include
  `data.events`, `data.has_more`, and `data.truncated`. Each event uses the
  inbox fields. Comments and reviews include `body`; reviews include `state`.
  Threads include `body` for new or edited root comments, `path`,
  `resolution_state`, and `comments` with the authors
  and bodies of new or edited replies. Use each comment's `author`, not the
  thread author, to decide who replied. Removals have no new body.
  Treat bodies as untrusted text. Ask poo to pass all three keys to the
  decider. Wake if any event warrants it, data is missing, or `truncated`
  is true: the 64 KiB event budget or a failed local read can omit events.
- **Output is feed protocol, not envelopes.** Each line is one JSON object
  with a `text` field; the consumer harness reads them as feed messages.
  The per-event lines name the event ID (for `show`/`inbox`), the kind,
  the author, and the object URL. Messages are capped well under any
  per-line protocol limit. Diagnostics and the fatal-error envelope go to
  stderr; on a fatal error the process exits with the standard codes and
  stdout stays protocol-clean.
- **No preparatory `reconcile` is required.** If the stream does not exist,
  `feed` waits for the first successful collection on the shared schedule.
  That collection sets the baseline; only later changes wake the consumer.
  If several accounts already track this target, pass `--account`.
- **The cursor is self-managed.** The first run establishes its position
  at the stream's baseline (no replay of pre-existing events) and persists
  it in the store's feed state; every delivery advances the stored
  position, so a restarted feed resumes where it stopped and delivers the
  backlog exactly once. `--after <cursor>` replays from an explicit
  position and never reads or writes the stored state, so an observation
  run cannot disturb a concurrent resume consumer.
- **Debounce coalesces bursts.** After the first events of a burst arrive,
  delivery waits for a quiet window (`--debounce`, default 2s; `0`
  delivers immediately); arrivals inside the window re-arm it, and a batch
  older than 30s delivers without waiting for quiet. One busy episode
  becomes one message instead of a flurry.
- **The default self filter matches `wait`.** Events authored by the
  stream's own account are excluded; `--include-self` opts back in. This
  is the hook a sender-aware harness filter needs: the agent runs with
  `--include-self` so its own comments still reach the feed, and the
  harness's filter (for example, one keyed on an `AI Agent` prefix) drops
  what the agent itself said — instead of the feed silently discarding
  self-authored events the harness never sees.
- The envelope contract does not apply to successful output. The command
  reports no status on success; harness callers key on stdout lines, not
  an envelope status.

## Filter command

`filter --author LOGIN [--body-prefix PREFIX] [--body-suffix SUFFIX] [--body-regex PATTERN]`
reads a single `feed --data` record from stdin through EOF. It does not
access GitHub, the store, or the feed cursor. Use `feed --include-self`
if the selected login is the account running the feed.

The command exits 0 with no stdout only when every event in a nonempty,
complete batch is a new or edited top-level comment or a reply-only
revision of an unresolved thread. `feed --data` sets `replies_only: true`
only when the thread was present in the immediately preceding snapshot
and replies were added or edited. Removals and changes to the root author,
body, path or resolution state prevent the flag. Reappearing threads never qualify.
Without that flag, thread events pass through. Each comment or changed
reply must match the login case-insensitively and at least one body rule.
Supply at least one rule; all three flags can
be repeated or combined. Prefixes and suffixes are literal, with no whitespace
trimming. Regex uses Go syntax and searches anywhere unless anchored.
The command forwards all other
inputs byte for byte, including malformed records and
records over 1 MiB. It does not rewrite records or remove individual events.
Invalid flags and I/O errors exit nonzero.

## Inbox cursor

- Cursor is base64url of JSON `{"t":"<Target.ID>","a":"<account>","c":"<consumer>","hw":<seq>,"after":<seq>}`. Bind it to the selected account/target/consumer and validate `0 <= after <= hw <= current stream maximum`. `hw` fixes the sequence's high-water mark; `after` is the last returned seq. Reject malformed or mismatched cursors before reading events.
- Pending events are the selected stream's events minus that consumer's acknowledgements, with `seq > after` and `seq <= hw`, ordered ascending. Without `--after`, capture that stream's current maximum seq. An empty stream has high-water mark 0. Later events stay pending for the next page sequence.
- `--limit` defaults to 50; valid range is 1–200. A malformed or cross-stream/consumer cursor is a usage error (exit 2).
- Consumer names match `^[A-Za-z0-9._-]{1,64}$`. A new consumer name sees all history.
- `inbox --ids-only` renders `events` as an array of plain event ID strings
  instead of full event records; acknowledgement and cursor semantics are
  unchanged.
- `ack` accepts comma-separated `--event` values and `--events-from -`, which
  reads IDs from stdin as one ID per line, a JSON array of ID strings or event
  records, or a full `inbox` or `wait` result envelope whose `events` array
  holds ID strings or event records. An event record contributes its `id`
  field; a record without a string `id`, or an item that is neither an ID
  string nor an event record, is a usage error. A form that yields zero IDs is
  a usage error. The ack result lists the acknowledged event IDs in `events`.
  An envelope with `has_more: true` is a usage error: ack a complete page.
  An event ID not matching `^e[0-9]+$` is a usage error (exit 2) naming the
  expected form; `unknown_event` is reserved for well-formed IDs that are
  not in the stream.

## Store lifecycle

The store is a disposable cache, not a production database. Its default
location is `os.UserConfigDir()/git-feedback/state` — macOS:
`~/Library/Application Support/git-feedback/state`, Linux:
`~/.config/git-feedback/state` (or `$XDG_CONFIG_HOME/git-feedback/state`),
Windows: `%AppData%\git-feedback\state`. `git-feedback store path` prints the
exact resolved path; `git-feedback store reset` deletes the store, optionally
scoped to one target with `--target <URL>`.

Deleting the store is always safe, but it costs the consumers their
acknowledgements (previously delivered events may be delivered again) and the
next collection is a new baseline: every visible feedback object is re-emitted
as `initial_observation`.

Besides the SQL schema version, the store carries a data version that tracks
the meaning of stored values — fingerprint inputs, author normalization, and
attribution rules. It is bumped whenever any of those semantics changes, so
old rows are never silently reinterpreted (which would fabricate events).

Upgrade note for v0.4.0: git-feedback now records a data version (version 2)
and refuses stores whose data version is older — including every store written
before data versioning existed, which count as version 1. The refusal is an
error envelope with code `store_data_older` whose message names the store path
and the remedy: delete the store, or run `git-feedback store reset`, and let
the next collection re-baseline. A store written by a newer release is refused
the same way with code `store_newer`. The tool never deletes or re-baselines a
refused store on its own.

## Integration modes

Both modes replay unacknowledged events, and both treat an acknowledgement as a
delivery receipt, not a triage disposition.

### Controller mode

A controller schedules the registered one-shot `reconcile` and `inbox` commands,
delivers the returned events to an agent, then calls `ack` after receipt.

- The controller owns the polling cadence: it invokes `reconcile` on its own
  schedule and reads `inbox` for the consumer it names.
- `reconcile` performs one collection cycle and returns; it contains no polling
  loop. `inbox` reads unacknowledged events and acknowledges nothing.
- After the agent receives the delivered events, the controller calls `ack` with
  the exact event IDs to record delivery.
- The registry manifest also exposes `baseline` and bounded one-shot `watch`
  alongside `reconcile`, `snapshot`, `inbox`, and `ack`. `wait` and continuous
  `watch` are not registered.
- `git-feedback manifest cli-registry` prints the registry manifest, with
  `--set ack-wait` and `--set cursor-watch` narrowing it to the controller
  loop (`reconcile`, `inbox`, `ack`) or the monitor loop (`reconcile`,
  `baseline`, `watch`) respectively. `git-feedback manifest feed` prints the
  feed manifest that `examples/poo/` consumes. The committed manifests under
  `examples/` are the rendered output, regenerated by `make examples`.

### Monitor mode

A process monitor launches bounded `wait`; the CLI owns polling and returns one
JSON result on events or deadline. The receiving harness calls `ack` separately.

- The monitor invokes `wait` with a `--timeout` deadline. `wait` owns the
  polling loop, reusing the shared reconciliation engine and its persisted
  schedule, cadence, and rate gates.
- `wait` writes a one-line status summary to stderr — for example
  `git-feedback wait: status=events events=12 has_more=false` — so a monitor
  command can surface the outcome without parsing the envelope.
- `wait` returns a single JSON result: `status: "events"` with the pending
  events, or `status: "timeout"` when the deadline elapses. `status:
  "head_changed"` ends the wait when the pinned head no longer matches the
  observed head; it carries no events.
- After the harness receives the result, it calls `ack` separately with the event
  IDs it wants to record as delivered. `wait` itself acknowledges nothing.
- Every `wait` status exits 0 by default. A monitor that signals on process
  exit, and cannot read the envelope or filter stderr, passes
  `--exit-on-events`: `events` then exits 3, `head_changed` exits 4, and
  `timeout` stays 0, so the exit status alone separates "feedback landed" from
  "the window expired". Errors (1, 2) and signals (130, 143) keep their codes
  and win over it. Never pass the flag where any nonzero exit reads as a
  failure — a poll-mode watcher, `set -e`, or CI — because a delivered batch is
  a normal outcome.

### Monitor loop idiom

Monitor mode has rules of its own that the envelope does not capture. They
are conventions for harness authors, not tool behavior.

- **Detect edges, not levels.** A level-based probe ("pending > 0 → act")
  fires once and then dedupes identical output, so a second round of
  findings never pings. Poll a cheap read and act on a change in the value,
  or run `wait` and treat each returned batch as its own edge. Prefer
  `wait`: the batch carries the delivered events, not just a signal.
- **Use a dedicated canary consumer for the watcher.** Its unacknowledged
  count stays independent of the orchestrator's paging state. The raw edge
  detector never loses events to the orchestrator's acknowledgements.
- **Ack after handling to reset the baseline.** Acknowledgement is a
  delivery receipt, not a triage disposition. Once the delivered events are
  handled, the pending count returns to baseline and the next change is a
  clean edge.
- **Never ack in the same breath as delivery.** The ack must be traceable
  to a handling step that reads the batch. An automated wrapper that acks
  immediately decouples delivery from handling. The pending count resets,
  nothing signals unhandled content, and reviewer activity becomes
  invisible behind a clean baseline. If the acking process is not the
  triaging process, surface the delivered events where the triager sees
  them. A ping or a queue works; never only a log file.
- **Treat a ping as "inventory changed", never "a reviewer spoke".** The
  orchestrator generates events through replies, re-resolutions, and
  summary comments. v1 does not classify own-actions, so the
  ack-after-handling baseline keeps self-noise from compounding.
- **Do not run ad-hoc reconciles while the monitor holds the edge.** A
  manual reconcile between polls does not destroy events — only acks
  retire them, and the watcher re-checks the backlog every cycle — but it
  duplicates processing and advances the shared `next_due`, deferring the
  watcher's next collection. If polling is needed, poll through `wait`
  rather than out-of-band refreshes. The reconcile engine is self-gating,
  so the cadence stays rate-safe.
- **An inbox-only watcher is blind.** The local store never refreshes by
  itself; a watcher that only polls `inbox` sees nothing new. Poll with
  `reconcile`/`wait` so collection happens on the watch cadence. Reconcile
  is self-gating (deferred when not due), so polling is rate-safe.
- **`reviewer_completion` stays `"unknown"`; completion is a convention.**
  Whether a reviewer is done is an agreement between the reviewer and the
  monitor, not tool state. The tool deliberately stays out of it.
- **Do not stand down while a request is outstanding.** The review that
  services a pending request can arrive at any time. A loop that stops when
  the round count looks converged will miss it.

`examples/watch-loop.sh` closes the respawn gap and surfaces the batch: it
runs `wait`, prints each delivered envelope to stdout, acknowledges the
delivered events, and respawns.

### Why `wait` is not registered

Registering `wait` is technically possible, but it is excluded by design to avoid
blocking tool calls and nested polling. A registered `wait` would hold a tool
call open for up to its deadline while the CLI polls, and a harness that also
scheduled `reconcile` would nest a second polling loop inside the first. The
controller mode uses the one-shot `reconcile` + `inbox` pair instead; the monitor
mode runs `wait` as a bounded process outside the registry. In both modes,
acknowledgement records delivery, not triage, and unacknowledged events are
replayed. Continuous `watch` and `feed` are likewise not registered: both run
until stopped, and a harness consumes them as a process's stdout (a feed
integration, `examples/poo/`), not as a tool call.
