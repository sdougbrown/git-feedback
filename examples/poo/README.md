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
  authored instead of silently dropping them. This is deliberate: poo's
  question filter is sender-aware (`from` + text), so the harness — not the
  CLI — decides what to do with the agent's own comments. A session whose
  workflow prefixes agent comments with `AI Agent` sets its filter question
  so those are dropped and human comments are delivered:

  ```
  subscribe_feed {
    "feed": "git-feedback",
    "scope": {"url": "https://github.com/owner/name/pull/7"},
    "prompt": "Does this message report feedback from a human (not the agent's own AI Agent comments)?",
    "min_no_probability": 0.9
  }
  ```

  Without `--include-self`, self-authored events never reach the harness at
  any filter setting, because the CLI filters them at delivery.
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
