# poo feed integration

This directory wires `git-feedback` into [poo](https://poo.douggo.com) as an
optional, scoped command feed. An agent session subscribes to one target and
is woken as review feedback is collected — the feed's cursor is self-managed,
so a durable session resumes where it stopped across restarts.

## The manifest

`feeds.json` declares one optional feed:

- **`scope.url`** — the pull request or issue URL to follow. The scope
  pattern accepts PR (`/pull/N`) and issue (`/issues/N`) URLs only. Subscribe
  with `subscribe_feed {"feed": "git-feedback", "scope": {"url": "<URL>"}}`.
- **`GIT_FEEDBACK_URL: scope:url`** — poo resolves scope values only
  through env references (the command argv is passed through literally), so
  the subscribed URL reaches the CLI as an environment variable and the
  command expands it into the required positional.
- **`--include-self`** — the feed delivers events the stream's own account
  authored instead of silently dropping them. Keep this flag when a human
  and an agent share a GitHub account.
- **`--debounce 2s`** — one busy episode (a review plus its comments landing
  together) is coalesced into one wake-up instead of a flurry.
- **`restart: true`** — a feed that exits (crash, protocol fault, network
  death) is restarted with backoff; the self-managed cursor means the
  restart resumes, never replays.
- **`max_pending: 4`** — a burst bigger than the queue drops the oldest
  records, not the newest; the debounced delivery keeps the queue shallow.
  The undelivered events remain replayable through `inbox`/`wait`, and the
  feed's cursor only advances past what it actually delivered.

## Installing

Point poo at this directory (or copy `feeds.json` into
`$XDG_CONFIG_HOME/poo/feeds/`):

```
poo --feeds-path /path/to/git-feedback/examples/poo/feeds.json
```

The feed needs no other configuration: `git-feedback` resolves the GitHub
account through the `gh` CLI and keeps its state in the per-user store, so
the feed session and any interactive `git-feedback` use share one
observation stream.

## Filter marked comments without a decision model

The default manifest does not filter records. To opt in, copy `feeds.json`,
add `--data` to the shell command string, and add this property to the
`git-feedback` feed. Use git-feedback 0.10.0 or later and put `jq` on the feed's
`PATH`. Replace the absolute script path, GitHub login, and literal marker.

```json
"filter": {
  "command": ["sh", "/absolute/path/to/filter-feedback.sh", "your-login", "👾 AI Agent"]
}
```

Subscribe without a prompt override. The filter drops a complete batch only
if every event is a new or edited top-level comment by that login and its
body begins with the marker, with or without Markdown backticks. A batch
with a marked comment and an unmarked reply passes through unchanged.
Thread events also pass through: a revision can combine comment edits with
changes to the thread itself.

Missing or truncated data and batches with `has_more: true` pass through.
If `jq` fails or is missing, the script writes the original record and exits
successfully. This cannot protect against poo failing to launch the filter
or rejecting its output; those failures suspend the feed.
