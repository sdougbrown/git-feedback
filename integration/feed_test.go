package integration

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sdougbrown/git-feedback/internal/forge"
	"github.com/sdougbrown/git-feedback/internal/github"
	"github.com/sdougbrown/git-feedback/internal/store"
)

// runFeed runs one bounded feed invocation and returns its stdout. The
// feed's stdout is protocol records, not an envelope, so this bypasses
// runOK's envelope decode.
func runFeed(t *testing.T, env []string, dir string, flags ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	args := append([]string{"feed", testURL}, append(flags, stateArg(dir)...)...)
	cmd := exec.CommandContext(ctx, filepath.Join(repoRoot, "bin", "git-feedback-test"), args...)
	cmd.Env = env
	var out, errb strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		t.Fatalf("feed run failed: %v (stderr=%q stdout=%q)", err, errb.String(), out.String())
	}
	return out.String()
}

// feedLines splits one feed run's stdout into its protocol records. Any
// stdout byte that is not part of a JSON record fails the test: the feed's
// stdout must stay protocol-clean.
func feedLines(t *testing.T, stdout string) []map[string]any {
	t.Helper()
	var lines []map[string]any
	dec := json.NewDecoder(strings.NewReader(stdout))
	for {
		var m map[string]any
		if err := dec.Decode(&m); err != nil {
			if err == io.EOF {
				break
			}
			t.Fatalf("feed stdout is not clean protocol records: %v (stdout=%q)", err, stdout)
		}
		lines = append(lines, m)
	}
	return lines
}

// feedMessageEvents counts the events one feed message reports by parsing
// the leading count line.
func feedMessageEvents(t *testing.T, m map[string]any) int {
	t.Helper()
	text, _ := m["text"].(string)
	if text == "" {
		t.Fatalf("feed message carries no text: %v", m)
	}
	var n int
	if _, err := fmt.Sscanf(text, "git-feedback: %d new feedback event(s)", &n); err != nil {
		t.Fatalf("feed message text %q does not start with the count line", text)
	}
	return n
}

// publishThreadDelta exports the stream's current snapshot through the
// snapshot command, appends one nested reply to the seeded thread, and
// republishes it under the same head. The delta is exactly one thread
// revision — no head_changed or not_observed side events — so feed
// assertions count what they mean to count.
func publishThreadDelta(t *testing.T, env []string, dir, author string) {
	t.Helper()
	publishThreadComment(t, env, dir, "TC2", 2, "a fresh reply", author)
}

// publishThreadComment exports the stream's current snapshot through the
// snapshot command, appends one new comment to the seeded thread, and
// republishes it under the same head. The delta is exactly one thread
// revision — no head_changed or not_observed side events — so feed
// assertions count what they mean to count.
func publishThreadComment(t *testing.T, env []string, dir, id string, dbid int64, body, author string, edits ...func(*forge.Thread)) {
	t.Helper()
	baseline := runOK(t, env, 60*time.Second, append([]string{"baseline", testURL, "--json"}, stateArg(dir)...)...)
	var sum struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(baseline["snapshot"], &sum); err != nil {
		t.Fatalf("baseline snapshot field: %v", err)
	}
	out := filepath.Join(t.TempDir(), "snapshot.json")
	runOK(t, env, 60*time.Second, "snapshot", testURL, "--snapshot", sum.ID, "--output", out, "--json", "--state-dir", dir)
	bodyBytes, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var export struct {
		Head     string          `json:"head"`
		Account  string          `json:"account"`
		Threads  []forge.Thread  `json:"threads"`
		Reviews  []forge.Review  `json:"reviews"`
		Comments []forge.Comment `json:"comments"`
	}
	if err := json.Unmarshal(bodyBytes, &export); err != nil {
		t.Fatal(err)
	}
	export.Threads[0].Comments = append(export.Threads[0].Comments, forge.ThreadComment{
		ID: id, DatabaseID: dbid, URL: testURL + "#discussion_" + id,
		Author: author, Body: body, CreatedAt: time.Now().UTC(),
	})
	for _, edit := range edits {
		edit(&export.Threads[0])
	}
	target, err := github.ParseTarget(testURL)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(dir, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.Publish(context.Background(), store.PublishInput{
		Target: target, Account: export.Account,
		Snapshot: &forge.Snapshot{
			Head:     export.Head,
			HasHead:  true,
			Threads:  export.Threads,
			Reviews:  export.Reviews,
			Comments: export.Comments,
		},
	}); err != nil {
		t.Fatal(err)
	}
}

func TestFilterPreservesMixedThreadChanges(t *testing.T) {
	for name, edit := range map[string]func(*forge.Thread){
		"path":    func(th *forge.Thread) { th.Path = "moved.go" },
		"removal": func(th *forge.Thread) { th.Comments = th.Comments[1:] },
	} {
		t.Run(name, func(t *testing.T) {
			stub := newStub(t)
			env := feedEnv(fakeGHPath(t), stub.srv.URL)
			dir := testState(t)
			seedPublished(t, env, dir)
			publishThreadComment(t, env, dir, "TC2", 2, "earlier", "rev")
			runFeed(t, env, dir, "--timeout", "1s")
			publishThreadComment(t, env, dir, "TC3", 3, "bot: fixed", "agent", edit)
			out := runFeed(t, env, dir, "--timeout", "3s", "--debounce", "200ms", "--data")
			if !strings.Contains(out, "bot: fixed") {
				t.Fatalf("missing marked reply: %s", out)
			}
			cmd := exec.CommandContext(t.Context(), filepath.Join(repoRoot, "bin", "git-feedback-test"), "filter", "--author", "agent", "--body-prefix", "bot:")
			cmd.Stdin = strings.NewReader(out)
			if got, err := cmd.Output(); err != nil || string(got) != out {
				t.Fatalf("filter: %v, got %q, want %q", err, got, out)
			}
		})
	}
}

// TestFeedBurstCoalescesIntoOneMessage: a burst of events is coalesced
// into one delivered message — the debounce behavior docs/contract.md pins
// as the feed's headline delivery promise to a harness.
func TestFeedBurstCoalescesIntoOneMessage(t *testing.T) {
	stub := newStub(t)
	env := feedEnv(fakeGHPath(t), stub.srv.URL)
	dir := testState(t)
	seedPublished(t, env, dir)

	// Initialize the stored cursor at the baseline so the run below
	// delivers only new activity.
	runOK(t, env, 60*time.Second, append([]string{"feed", testURL, "--timeout", "1s"}, stateArg(dir)...)...)

	// A burst: two thread revisions land back-to-back, so both are
	// pending within one debounce window.
	publishThreadComment(t, env, dir, "TC2", 2, "a first reply", "rev", func(th *forge.Thread) { th.IsOutdated = !th.IsOutdated })
	publishThreadComment(t, env, dir, "TC3", 3, "a second reply", "other")

	out := runFeed(t, env, dir, "--timeout", "5s", "--debounce", "500ms", "--data", "--limit", "1")
	lines := feedLines(t, out)
	if len(lines) != 1 {
		t.Fatalf("a two-event burst delivered %d messages, want one coalesced message: %s", len(lines), out)
	}
	if n := feedMessageEvents(t, lines[0]); n != 2 {
		t.Fatalf("the coalesced message reports %d events, want 2: %s", n, out)
	}
	var record struct {
		Data struct {
			Events []struct {
				ID          string
				Body        *string
				RepliesOnly bool `json:"replies_only"`
				Comments    []forge.ThreadComment
			}
			HasMore   bool `json:"has_more"`
			Truncated bool
		}
	}
	if err := json.Unmarshal([]byte(out), &record); err != nil || record.Data.HasMore || record.Data.Truncated || len(record.Data.Events) != 2 {
		t.Fatalf("incomplete data: %v %s", err, out)
	}
	for i, event := range record.Data.Events {
		if event.Body != nil {
			t.Fatalf("reply-only revision repeated the thread root: %s", out)
		}
		if !event.RepliesOnly || event.ID == "" || len(event.Comments) != 1 || event.Comments[0].Body != []string{"a first reply", "a second reply"}[i] || event.Comments[0].Author != []string{"rev", "other"}[i] {
			t.Fatalf("wrong comment delta for event %d: %s", i, out)
		}
	}
}

// TestFeedSecondArrivalReArmsWindow: an arrival landing inside the
// debounce window of a pending batch re-arms the window instead of
// delivering, so two separate arrivals collapse into one message. This is
// the re-arm half of the coalescing contract; the burst test above covers
// two queued pages.
func TestFeedSecondArrivalReArmsWindow(t *testing.T) {
	stub := newStub(t)
	env := feedEnv(fakeGHPath(t), stub.srv.URL)
	dir := testState(t)
	seedPublished(t, env, dir)

	baseline := runOK(t, env, 60*time.Second, append([]string{"baseline", testURL, "--json"}, stateArg(dir)...)...)
	cursor := stringField(t, baseline, "next_cursor")

	// Queue the first reply before startup. The next verification then
	// belongs to the debounce wait, not an initial collection. Gate remote
	// reads so the stale stub thread cannot undo the local replies.
	publishThreadDelta(t, env, dir, "rev")
	stub.exhaustGraphQL(5, time.Now().Add(time.Hour))
	verify := stub.count("verify") + 1
	release := stub.hangVerification()
	feedCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	feedBin := filepath.Join(repoRoot, "bin", "git-feedback-test")
	feedArgs := append([]string{
		"feed", testURL, "--after", cursor, "--timeout", "8s", "--debounce", "1500ms",
	}, stateArg(dir)...)
	feedCmd := exec.CommandContext(feedCtx, feedBin, feedArgs...)
	feedCmd.Env = env
	feedOut, err := feedCmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := feedCmd.Start(); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(feedOut)

	stub.waitForCount(t, "verify", verify)
	publishThreadComment(t, env, dir, "TC3", 3, "a second reply", "rev")
	close(release)

	line, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("feed delivered no message: %v", err)
	}
	var msg map[string]any
	if err := json.Unmarshal([]byte(line), &msg); err != nil {
		t.Fatalf("feed line is not one JSON object: %v (%q)", err, line)
	}
	if n := feedMessageEvents(t, msg); n != 2 {
		t.Fatalf("the re-armed window delivered %d events, want both in one message: %q", n, line)
	}

	// The bounded feed exits 0 after its timeout flush.
	if err := feedCmd.Wait(); err != nil {
		t.Fatalf("feed run failed: %v", err)
	}
}

// feedEnv adds the test cadence override: the feed's polling cycle runs
// at the overridden min interval instead of the pinned 60s.
func feedEnv(fakeGH, apiURL string) []string {
	return testEnv(fakeGH, apiURL, map[string]string{"GIT_FEEDBACK_MIN_INTERVAL": "100ms"})
}

// TestFeedColdStartDeliversProtocolLines: a fresh stream's first feed run
// initializes its cursor at the stream baseline (no replay of pre-existing
// events), then delivers later activity as poo command-feed records — one
// JSON object per line with a text field.
func TestFeedColdStartDeliversProtocolLines(t *testing.T) {
	stub := newStub(t)
	env := feedEnv(fakeGHPath(t), stub.srv.URL)
	dir := testState(t)
	feedCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	feedBin := filepath.Join(repoRoot, "bin", "git-feedback-test")
	feedArgs := append([]string{
		"feed", testURL, "--timeout", "18s", "--debounce", "300ms",
	}, stateArg(dir)...)
	feedCmd := exec.CommandContext(feedCtx, feedBin, feedArgs...)
	feedCmd.Env = env
	feedOut, err := feedCmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := feedCmd.Start(); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(feedOut)

	// Change the fixture only after the feed has saved its baseline.
	stub.waitForCount(t, "threads", 1)
	st, err := store.Open(dir, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	target, err := github.ParseTarget(testURL)
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, ok, err := st.FeedState(feedCtx, target.ID, "alice"); err == nil && ok {
			break
		}
		select {
		case <-feedCtx.Done():
			t.Fatal("feed never saved the first baseline")
		case <-time.After(20 * time.Millisecond):
		}
	}
	stub.setThreads(`{"data":{"repository":{"pullRequest":{"reviewThreads":{"totalCount":1,"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[{"id":"T1","isOutdated":false,"isResolved":false,"path":"main.go","comments":{"totalCount":2,"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[{"id":"TC1","body":"please fix","createdAt":"2026-01-01T00:00:00Z","author":{"login":"rev"}},{"id":"TC2","body":"a fresh reply","createdAt":"2026-01-01T00:01:00Z","author":{"login":"rev"}}]}}]}}},"rateLimit":{"remaining":5000,"limit":5000,"resetAt":"2026-02-01T00:00:00Z"}},"errors":null}`)

	line, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("feed delivered no message: %v", err)
	}
	var msg map[string]any
	if err := json.Unmarshal([]byte(line), &msg); err != nil {
		t.Fatalf("feed line is not one JSON object: %v (%q)", err, line)
	}
	if _, ok := msg["data"]; ok {
		t.Fatal("default feed disclosed structured data")
	}
	text, _ := msg["text"].(string)
	if !strings.Contains(text, "1 new feedback event(s)") || !strings.Contains(text, "revision thread") || !strings.Contains(text, "by rev") {
		t.Fatalf("feed message text = %q", text)
	}

	// The bounded feed exits 0 after its timeout flush.
	if err := feedCmd.Wait(); err != nil {
		t.Fatalf("feed run failed: %v", err)
	}
}

// TestFeedCursorResumesWithoutReplay: the second feed run resumes from the
// stored cursor, delivering the events that landed while it was down
// exactly once; a third run has nothing to deliver.
func TestFeedCursorResumesWithoutReplay(t *testing.T) {
	stub := newStub(t)
	env := feedEnv(fakeGHPath(t), stub.srv.URL)
	dir := testState(t)
	seedPublished(t, env, dir)

	// First run, bounded and idle: it initializes and persists the
	// baseline cursor without delivering anything.
	runOK(t, env, 60*time.Second, append([]string{"feed", testURL, "--timeout", "1s"}, stateArg(dir)...)...)

	// Events published before the restart are the backlog the next run
	// must deliver.
	publishThreadDelta(t, env, dir, "rev")

	out := runFeed(t, env, dir, "--timeout", "5s", "--debounce", "200ms")
	total := 0
	for _, m := range feedLines(t, out) {
		total += feedMessageEvents(t, m)
	}
	if total != 1 {
		t.Fatalf("resume delivered %d events across the run, want exactly the one new event: %s", total, out)
	}

	// The stored cursor advanced with the delivery: a third run has
	// nothing to deliver.
	out = runFeed(t, env, dir, "--timeout", "1s")
	if n := len(feedLines(t, out)); n != 0 {
		t.Fatalf("third run delivered %d message(s), want none", n)
	}
}

func TestFeedDataReplayFromFirstEvent(t *testing.T) {
	stub := newStub(t)
	env := feedEnv(fakeGHPath(t), stub.srv.URL)
	dir := testState(t)
	seedPublished(t, env, dir)
	baseline := runOK(t, env, 60*time.Second, append([]string{"baseline", testURL}, stateArg(dir)...)...)
	// Preserve the stream generation but replay from before its initial observation.
	raw, err := base64.RawURLEncoding.DecodeString(stringField(t, baseline, "next_cursor"))
	if err != nil {
		t.Fatal(err)
	}
	var pos map[string]any
	if err := json.Unmarshal(raw, &pos); err != nil {
		t.Fatal(err)
	}
	pos["after"] = 0
	raw, err = json.Marshal(pos)
	if err != nil {
		t.Fatal(err)
	}
	out := runFeed(t, env, dir, "--after", base64.RawURLEncoding.EncodeToString(raw), "--data", "--debounce", "0", "--timeout", "1s")
	var record struct {
		Data struct {
			Truncated bool
			Events    []struct {
				Kind string `json:"object_kind"`
				Body string
			}
		}
	}
	if err := json.Unmarshal([]byte(out), &record); err != nil {
		t.Fatal(err)
	}
	items := record.Data.Events
	if record.Data.Truncated || len(items) != 2 || items[0].Kind != "target" || items[1].Kind != "thread" || items[1].Body != "please fix" {
		t.Fatalf("incomplete replay: %s", out)
	}
}

// TestFeedReplayAfterLeavesStoredState: --after pins the start position
// explicitly and never reads or writes the stored feed state, so a replay
// run neither advances the position nor disturbs a concurrent resume
// consumer.
func TestFeedReplayAfterLeavesStoredState(t *testing.T) {
	stub := newStub(t)
	env := feedEnv(fakeGHPath(t), stub.srv.URL)
	dir := testState(t)
	seedPublished(t, env, dir)

	// Establish a stored position at the initial baseline.
	runOK(t, env, 60*time.Second, append([]string{"feed", testURL, "--timeout", "1s"}, stateArg(dir)...)...)
	baseline := runOK(t, env, 60*time.Second, append([]string{"baseline", testURL, "--json"}, stateArg(dir)...)...)
	cursor := stringField(t, baseline, "next_cursor")

	// One thread revision is pending for the resume consumer.
	publishThreadDelta(t, env, dir, "rev")

	// Replay from the initial baseline cursor: the stream's events deliver
	// without touching the stored position.
	out := runFeed(t, env, dir, "--after", cursor, "--timeout", "5s", "--debounce", "200ms")
	if n := len(feedLines(t, out)); n == 0 {
		t.Fatalf("replay delivered nothing: %s", out)
	}

	// The stored position is untouched: the resume consumer still sees
	// its pending event.
	resume := runFeed(t, env, dir, "--timeout", "5s", "--debounce", "200ms")
	total := 0
	for _, m := range feedLines(t, resume) {
		total += feedMessageEvents(t, m)
	}
	if total != 1 {
		t.Fatalf("resume after replay delivered %d events, want 1: %s", total, resume)
	}
}

// TestFeedIncludeSelf: self-authored events are excluded by default and
// delivered with --include-self, matching inbox and wait. This is the
// flag a poo agent sets so its own AI Agent comments route through the
// harness question filter instead of being silently dropped.
func TestFeedIncludeSelf(t *testing.T) {
	stub := newStub(t)
	env := feedEnv(fakeGHPath(t), stub.srv.URL)
	dir := testState(t)
	seedPublished(t, env, dir)

	runOK(t, env, 60*time.Second, append([]string{"feed", testURL, "--timeout", "1s"}, stateArg(dir)...)...)

	// A reply authored by the stream's own account is filtered by default.
	publishThreadDelta(t, env, dir, "alice")
	if out := runFeed(t, env, dir, "--timeout", "5s", "--debounce", "200ms"); len(feedLines(t, out)) != 0 {
		t.Fatalf("self-authored revision delivered by default: %s", out)
	}

	// The same event, published again as new activity, delivers with
	// --include-self.
	publishThreadDelta(t, env, dir, "alice")
	out := runFeed(t, env, dir, "--include-self", "--timeout", "5s", "--debounce", "200ms")
	total := 0
	for _, m := range feedLines(t, out) {
		total += feedMessageEvents(t, m)
	}
	if total < 1 {
		t.Fatalf("--include-self delivered nothing: %s", out)
	}
}
