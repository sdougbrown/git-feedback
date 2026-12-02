package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/sdougbrown/git-feedback/internal/clock"
	"github.com/sdougbrown/git-feedback/internal/forge"
	"github.com/sdougbrown/git-feedback/internal/store"
	"github.com/sdougbrown/git-feedback/internal/tracker"
)

// feedDefaultDebounce is the pinned quiet period a feed collects event
// batches through before delivering one coalesced message. Bursts of
// activity on a busy target collapse into one delivery instead of a
// flurry of wake-ups at the harness.
const feedDefaultDebounce = 2 * time.Second

// feedMaxDwell caps how long the quiet window postpones one delivery. A
// target that never goes quiet still delivers at this pace.
const feedMaxDwell = 30 * time.Second

// feedMaxSummarizedEvents caps the per-event lines of one feed message;
// the remainder is summarized in a trailing line.
const feedMaxSummarizedEvents = 10

// feedMessageLimit bounds one feed message's size well under the 1 MiB
// per-line cap a poo command feed enforces. An oversized summary is
// truncated by the feed, never a protocol fault.
const feedMessageLimit = 64 * 1024

// feedEvent is one delivered event rendered inside a feed message.
type feedEvent struct {
	id         string
	kind       string
	objectKind string
	author     string
	url        string
	headBefore string
	headAfter  string
}

// feedLine renders one event as a short human-readable line. The line
// carries the event ID to show or ack with, what happened, who authored
// it, and where to read it.
func (e feedEvent) line() string {
	var b strings.Builder
	b.WriteString(e.id)
	b.WriteString(" ")
	b.WriteString(e.kind)
	b.WriteString(" ")
	b.WriteString(e.objectKind)
	if e.author != "" {
		b.WriteString(" by ")
		b.WriteString(e.author)
	}
	if e.kind == store.KindHeadChanged && (e.headBefore != "" || e.headAfter != "") {
		fmt.Fprintf(&b, " (%s → %s)", e.headBefore, e.headAfter)
	}
	if e.url != "" {
		b.WriteString(" ")
		b.WriteString(e.url)
	}
	return b.String()
}

// feedMessageText renders one delivery as the text of a feed message. The
// text carries a count line, one line per event up to the cap, and a
// trailing line when events were left out.
func feedMessageText(target forge.Target, events []store.Event, hasMore bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "git-feedback: %d new feedback event(s) on %s", len(events), target.URL)
	for i := range events {
		if i == feedMaxSummarizedEvents {
			fmt.Fprintf(&b, "\n… and %d more (read them with git-feedback inbox)", len(events)-i)
			break
		}
		ev := events[i]
		b.WriteString("\n")
		b.WriteString(feedEvent{
			id: ev.ID, kind: ev.Kind, objectKind: ev.ObjectKind, author: ev.Author,
			url: ev.URL, headBefore: ev.HeadBefore, headAfter: ev.HeadAfter,
		}.line())
	}
	if hasMore {
		b.WriteString("\nmore events are pending; they arrive with the next delivery")
	}
	text := b.String()
	if len(text) > feedMessageLimit {
		text = text[:feedMessageLimit] + " …"
	}
	return text
}

// feedMessage renders one delivery as a poo command-feed stdout record:
// one JSON object with the message text. `from` stays unset; the feed name
// already identifies the origin, and per-event author lines carry the
// authorship a sender-aware filter needs.
func feedMessage(target forge.Target, events []store.Event, hasMore bool) (string, error) {
	b, err := json.Marshal(map[string]string{"text": feedMessageText(target, events, hasMore)})
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// feedStart resolves the feed's starting cursor, account, and whether the
// run manages stored state. An explicit --after replays without touching
// stored state; resume mode reads the persisted cursor, initializing it
// from the stream baseline on the feed's first run. A missing stream is an
// error, matching baseline: there is no position to resume.
func feedStart(ctx context.Context, inv Invocation, target forge.Target, account string) (cursor string, resolved string, replay bool, err error) {
	if after := inv.Flags["after"]; after != "" {
		return after, account, true, nil
	}
	st, err := openHookedStore(inv, newClock(), store.DefaultBusyTimeout*time.Millisecond)
	if err != nil {
		return "", "", false, err
	}
	defer st.Close()
	if account == "" {
		accounts, err := st.AccountsForTarget(ctx, target.ID)
		if err != nil {
			return "", "", false, mapStoreError(err)
		}
		switch len(accounts) {
		case 1:
			account = accounts[0]
		case 0:
			return "", "", false, &statusError{
				code:    "unknown_stream",
				message: fmt.Sprintf("no initialized stream for %s; run reconcile first", target.ID),
			}
		default:
			return "", "", false, &statusError{
				code:    "ambiguous_account",
				message: fmt.Sprintf("multiple stored accounts (%s) for %s; pass --account", strings.Join(accounts, ", "), target.ID),
			}
		}
	}
	cursor, _, err = st.FeedState(ctx, target.ID, account)
	if err != nil {
		return "", "", false, mapStoreError(err)
	}
	if cursor == "" {
		base, err := st.StreamBaseline(ctx, target.ID, account)
		if err != nil {
			return "", "", false, mapStoreError(err)
		}
		cursor = base.Cursor
	}
	if err := st.PutFeedState(ctx, target.ID, account, cursor); err != nil {
		return "", "", false, mapStoreError(err)
	}
	return cursor, account, false, nil
}

// feedPersist advances the stored feed position after a delivery. The
// write follows the stdout write, so a crash between them replays the
// batch rather than losing it.
func feedPersist(inv Invocation, clk clock.Clock, targetID, account, cursor string) error {
	st, err := openHookedStore(inv, clk, store.DefaultBusyTimeout*time.Millisecond)
	if err != nil {
		return wrapStoreOpenError(err)
	}
	defer st.Close()
	if err := st.PutFeedState(context.Background(), targetID, account, cursor); err != nil {
		return mapStoreError(err)
	}
	return nil
}

// streamFeed runs the feed command. It reconciles the target on the
// shared engine cadence and writes one poo command-feed JSON line per
// delivery, coalescing bursts through the debounce quiet window. The
// cursor is managed here. Resume mode advances the stored position after
// each delivery, so a restarted feed resumes where it stopped. Replay
// mode (--after) leaves stored state untouched. Stdout carries feed
// protocol, not envelopes; the envelope contract applies only to the
// fatal-error line.
func streamFeed(ctx context.Context, inv Invocation, stdout, _ io.Writer) (any, error) {
	target, err := parseTarget(inv)
	if err != nil {
		return Result{}, err
	}
	debounce := feedDefaultDebounce
	if raw := inv.Flags["debounce"]; raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d < 0 {
			return Result{}, &usageError{Message: fmt.Sprintf("invalid --debounce %q (expected a duration such as 2s or 500ms)", raw)}
		}
		debounce = d
	}
	limit, err := parseLimit(inv)
	if err != nil {
		return Result{}, err
	}
	cursor, account, replay, err := feedStart(ctx, inv, target, inv.Flags["account"])
	if err != nil {
		return Result{}, err
	}

	clk := newClock()
	eng, err := newEngineBase(clk)
	if err != nil {
		return Result{}, err
	}
	eng.OpenStore = func(busy time.Duration) (*store.Store, error) { return openHookedStore(inv, clk, busy) }

	// The loop alternates between two wait shapes. With no batch pending,
	// the wait blocks on the engine cadence until events arrive. With a
	// batch pending, the wait is bounded by the debounce window. Events
	// landing inside the window join the batch and re-arm it. A window
	// that expires delivers the whole batch as one message. A batch older
	// than feedMaxDwell delivers without waiting for quiet, so a target
	// that never goes quiet still delivers at a steady pace.
	var (
		batch    []store.Event
		hasMore  bool
		dwellEnd time.Time
	)
	deliver := func() error {
		line, err := feedMessage(target, batch, hasMore)
		if err != nil {
			return &statusError{code: "internal", message: err.Error()}
		}
		if _, err := fmt.Fprintln(stdout, line); err != nil {
			return &statusError{code: "output_error", message: err.Error()}
		}
		if !replay {
			if err := feedPersist(inv, clk, target.ID, account, cursor); err != nil {
				return err
			}
		}
		batch, hasMore = nil, false
		return nil
	}
	for {
		if ctx.Err() != nil {
			// The --timeout deadline expired: flush any pending batch and
			// end the feed.
			if len(batch) > 0 {
				if err := deliver(); err != nil {
					return Result{}, err
				}
			}
			return Result{}, nil
		}
		if len(batch) > 0 && !clk.Now().Before(dwellEnd) {
			if err := deliver(); err != nil {
				return Result{}, err
			}
			continue
		}
		waitCtx, cancel := ctx, func() {}
		if len(batch) > 0 {
			waitCtx, cancel = context.WithTimeout(ctx, debounce)
		}
		res, err := eng.Wait(waitCtx, tracker.WaitInput{
			URL: inv.Args[0], Account: account, Cursor: cursor, Limit: limit,
			IncludeSelf:      inv.Bools["include-self"],
			SkipEmptyReviews: inv.Bools["skip-empty-reviews"],
			SkipHeadChanged:  inv.Bools["skip-head-changed"],
		})
		cancel()
		if err != nil {
			return Result{}, mapReconcileError(err)
		}
		if res.Status == tracker.StatusEvents {
			first := len(batch) == 0
			batch = append(batch, res.Events...)
			hasMore = hasMore || res.HasMore
			cursor = res.NextCursor
			if debounce == 0 {
				if err := deliver(); err != nil {
					return Result{}, err
				}
				continue
			}
			if first {
				dwellEnd = clk.Now().Add(feedMaxDwell)
			}
			continue
		}
		// The window expired (or the outer deadline ended an unbounded
		// wait with nothing pending; the ctx check above ends the feed).
		if len(batch) > 0 {
			if err := deliver(); err != nil {
				return Result{}, err
			}
		}
	}
}
