package cli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sdougbrown/git-feedback/internal/clock"
	"github.com/sdougbrown/git-feedback/internal/forge"
	"github.com/sdougbrown/git-feedback/internal/github"
	"github.com/sdougbrown/git-feedback/internal/store"
)

// handlerBaseTime is the fake clock origin for handler tests.
var handlerBaseTime = time.Date(2025, 3, 1, 12, 0, 0, 0, time.UTC)

// handlerURL is the canonical target URL for handler tests.
const handlerURL = "https://github.com/owner/name/pull/7"

// handlerTarget matches handlerURL.
func handlerTarget() forge.Target {
	return forge.NewTarget("github", "github.com", "owner/name", 7, handlerURL)
}

// handlerEnv installs the fake clock and returns the state directory with a
// fresh store for seeding.
func handlerEnv(t *testing.T) (dir string, st *store.Store, clk *clock.Fake) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), "state")
	clk = clock.NewFake(handlerBaseTime)
	prev := newClock
	newClock = func() clock.Clock { return clk }
	t.Cleanup(func() { newClock = prev })
	var err error
	st, err = store.Open(dir, store.Options{Clock: clk})
	if err != nil {
		t.Fatalf("open seed store: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	return dir, st, clk
}

// publish publishes one snapshot with feedback objects for account.
func publishHandler(t *testing.T, st *store.Store, account string) {
	t.Helper()
	snap := &forge.Snapshot{
		Head:           "headA",
		CollectedStart: handlerBaseTime.Add(-time.Minute),
		CollectedEnd:   handlerBaseTime,
		Threads:        []forge.Thread{{ID: "t1", Author: "rev", Body: "fix this", Path: "main.go"}},
		Reviews:        []forge.Review{{ID: "r1", Author: "rev", Body: "changes requested", State: "CHANGES_REQUESTED"}},
		Comments:       []forge.Comment{{ID: "c1", Author: "rev", Body: "note"}},
	}
	if _, err := st.Publish(context.Background(), store.PublishInput{
		Target: handlerTarget(), Account: account, Snapshot: snap,
	}); err != nil {
		t.Fatalf("publish: %v", err)
	}
}

// publishMixedHandler publishes one snapshot where account authors one of
// each feedback kind and "rev" authors the rest, so the self filter has
// something to catch.
func publishMixedHandler(t *testing.T, st *store.Store, account string) {
	t.Helper()
	snap := &forge.Snapshot{
		Head:           "headA",
		CollectedStart: handlerBaseTime.Add(-time.Minute),
		CollectedEnd:   handlerBaseTime,
		Threads: []forge.Thread{
			{ID: "t1", Author: account, Body: "own thread", Path: "a.go"},
			{ID: "t2", Author: "rev", Body: "rev thread", Path: "b.go"},
		},
		Reviews: []forge.Review{
			{ID: "r1", Author: account, Body: "own review", State: "APPROVED"},
			{ID: "r2", Author: "rev", Body: "rev review", State: "APPROVED"},
		},
		Comments: []forge.Comment{
			{ID: "c1", Author: account, Body: "own comment"},
			{ID: "c2", Author: "rev", Body: "rev comment"},
		},
	}
	if _, err := st.Publish(context.Background(), store.PublishInput{
		Target: handlerTarget(), Account: account, Snapshot: snap,
	}); err != nil {
		t.Fatalf("publish: %v", err)
	}
}

// runCLI runs one invocation and decodes the envelope.
func runCLI(t *testing.T, argv []string) (code int, env map[string]any, stdout string) {
	t.Helper()
	code, env, stdout, _ = runCLIStd(t, argv)
	return code, env, stdout
}

func runCLIStd(t *testing.T, argv []string) (code int, env map[string]any, stdout, stderr string) {
	t.Helper()
	var out, errBuf bytes.Buffer
	code = Run(argv, &out, &errBuf)
	if err := json.Unmarshal(out.Bytes(), &env); err != nil {
		t.Fatalf("stdout is not one JSON value: %v (%q)", err, out.String())
	}
	return code, env, out.String(), errBuf.String()
}

// assertContract asserts the envelope carries every contract field.
func assertContract(t *testing.T, env map[string]any) {
	t.Helper()
	for _, key := range []string{
		"schema", "command", "status", "target", "account", "observed_head",
		"expected_head", "snapshot", "attempt", "freshness", "reviewer_completion",
		"events", "has_more", "next_cursor", "export", "store", "object", "error",
	} {
		if _, ok := env[key]; !ok {
			t.Errorf("missing contract field %q", key)
		}
	}
	if env["schema"] != "git-feedback/v1" || env["reviewer_completion"] != "unknown" {
		t.Errorf("schema/reviewer_completion = %v/%v", env["schema"], env["reviewer_completion"])
	}
}

func TestReconcileBusyEnvelope(t *testing.T) {
	dir, st, _ := handlerEnv(t)
	// A live bootstrap lease makes the engine return busy before any
	// credential lookup or network access.
	if err := st.PutLease(context.Background(), "github.com", "", "other", handlerBaseTime.Add(time.Minute)); err != nil {
		t.Fatalf("put lease: %v", err)
	}
	code, env, _ := runCLI(t, []string{"reconcile", "--state-dir", dir, handlerURL})
	if code != 0 {
		t.Fatalf("exit = %d, want 0 (%v)", code, env["error"])
	}
	assertContract(t, env)
	if env["status"] != "busy" {
		t.Errorf("status = %v, want busy", env["status"])
	}
	target := env["target"].(map[string]any)
	if target["id"] != handlerTarget().ID || target["forge"] != "github" || target["host"] != "github.com" ||
		target["repo"] != "owner/name" || target["number"].(float64) != 7 {
		t.Errorf("target = %v", target)
	}
	if env["account"] != nil {
		t.Errorf("account = %v, want null without a verified session", env["account"])
	}
	if env["error"] != nil {
		t.Errorf("error = %v, want null", env["error"])
	}
}

func TestReconcileUnsupportedHostBeforeAuth(t *testing.T) {
	_, _, _ = handlerEnv(t)
	code, env, _ := runCLI(t, []string{
		"reconcile", "--state-dir", filepath.Join(t.TempDir(), "state"), "https://gitlab.com/o/r/pull/1",
	})
	if code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	assertContract(t, env)
	if env["status"] != "error" {
		t.Errorf("status = %v, want error", env["status"])
	}
	errObj := env["error"].(map[string]any)
	if errObj["code"] != "unsupported_host" {
		t.Errorf("error.code = %v, want unsupported_host", errObj["code"])
	}
	if env["target"] != nil {
		t.Errorf("target = %v, want null for an unsupported host", env["target"])
	}
}

func TestLocalWithoutStreamIsExplicitError(t *testing.T) {
	_, _, _ = handlerEnv(t)
	state := filepath.Join(t.TempDir(), "state")
	tests := []struct {
		name string
		argv []string
	}{
		{"snapshot", []string{"snapshot", "--snapshot", "s1", "--output", "out.json", "--state-dir", state, handlerURL}},
		{"inbox", []string{"inbox", "--consumer", "ci", "--state-dir", state, handlerURL}},
		{"ack", []string{"ack", "--consumer", "ci", "--event", "e1", "--state-dir", state, handlerURL}},
		{"show", []string{"show", "--event", "e1", "--state-dir", state, handlerURL}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, env, _ := runCLI(t, tc.argv)
			if code != 1 {
				t.Fatalf("exit = %d, want 1", code)
			}
			assertContract(t, env)
			errObj := env["error"].(map[string]any)
			if errObj["code"] != "unknown_stream" {
				t.Errorf("error.code = %v, want unknown_stream", errObj["code"])
			}
			if env["status"] != "error" {
				t.Errorf("status = %v, want error", env["status"])
			}
		})
	}
}

func TestFeedRejectsUnusableStateDirectory(t *testing.T) {
	file := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	var out, diag bytes.Buffer
	exit := Run([]string{"feed", "--state-dir", file, "--timeout", "200ms", handlerURL}, &out, &diag)
	if exit != 1 || out.Len() != 0 || !strings.Contains(diag.String(), "create state directory") {
		t.Fatalf("exit=%d stdout=%q stderr=%q", exit, out.String(), diag.String())
	}
}

func TestAmbiguousAccountError(t *testing.T) {
	dir, st, _ := handlerEnv(t)
	publishHandler(t, st, "alice")
	publishHandler(t, st, "bob")

	var out, diag bytes.Buffer
	exit := Run([]string{"feed", "--state-dir", dir, handlerURL}, &out, &diag)
	if exit != 1 || out.Len() != 0 || !strings.Contains(diag.String(), "multiple stored accounts (alice, bob) for "+handlerTarget().ID+"; pass --account") {
		t.Fatalf("ambiguous feed: exit=%d stdout=%q stderr=%q", exit, out.String(), diag.String())
	}

	code, env, _ := runCLI(t, []string{"inbox", "--consumer", "ci", "--state-dir", dir, handlerURL})
	if code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	errObj := env["error"].(map[string]any)
	if errObj["code"] != "ambiguous_account" {
		t.Errorf("error.code = %v, want ambiguous_account", errObj["code"])
	}
}

// TestLocalKindFlipEnvelope: a local command whose URL names a different
// kind than the stored stream is a caller error: it fails with the
// usage error (exit 2) naming the kind flip through localEnvelope,
// before any inbox read.
func TestLocalKindFlipEnvelope(t *testing.T) {
	dir, st, _ := handlerEnv(t)
	publishHandler(t, st, "alice")

	code, env, _ := runCLI(t, []string{"inbox", "--consumer", "ci", "--state-dir", dir, "https://github.com/owner/name/issues/7"})
	if code != 2 {
		t.Fatalf("exit = %d, want 2 (%v)", code, env["error"])
	}
	assertContract(t, env)
	if env["status"] != "error" {
		t.Errorf("status = %v, want error", env["status"])
	}
	errObj := env["error"].(map[string]any)
	if errObj["code"] != "usage" {
		t.Errorf("error.code = %v, want usage", errObj["code"])
	}
	if msg, _ := errObj["message"].(string); !strings.Contains(msg, "store reset --target") {
		t.Errorf("error.message = %q, want the kind-flip remedy", msg)
	}
}

func TestSnapshotCommand(t *testing.T) {
	dir, st, _ := handlerEnv(t)
	publishHandler(t, st, "alice")

	t.Run("exports the requested snapshot", func(t *testing.T) {
		out := filepath.Join(t.TempDir(), "snap.json")
		code, env, _ := runCLI(t, []string{
			"snapshot", "--snapshot", "s1", "--output", out, "--state-dir", dir, handlerURL,
		})
		if code != 0 {
			t.Fatalf("exit = %d, want 0 (%v)", code, env["error"])
		}
		assertContract(t, env)
		if env["status"] != "ok" {
			t.Errorf("status = %v, want ok", env["status"])
		}
		if env["account"] != "alice" {
			t.Errorf("account = %v, want alice", env["account"])
		}
		if obs, ok := env["observed_head"].(string); !ok || obs != "headA" {
			t.Errorf("observed_head = %v, want headA", env["observed_head"])
		}
		snap := env["snapshot"].(map[string]any)
		if snap["id"] != "s1" || snap["complete"] != true {
			t.Errorf("snapshot = %v", snap)
		}
		counts := snap["object_counts"].(map[string]any)
		if counts["thread"].(float64) != 1 || counts["review"].(float64) != 1 || counts["comment"].(float64) != 1 {
			t.Errorf("object_counts = %v", counts)
		}
		exp := env["export"].(map[string]any)
		if exp["path"] != out {
			t.Errorf("export.path = %v, want %s", exp["path"], out)
		}
		if digest, _ := exp["digest"].(string); len(digest) != 64 {
			t.Errorf("export.digest = %v", exp["digest"])
		}
	})

	t.Run("missing --snapshot is a usage error", func(t *testing.T) {
		code, env, _ := runCLI(t, []string{
			"snapshot", "--output", filepath.Join(t.TempDir(), "x.json"), "--state-dir", dir, handlerURL,
		})
		if code != 2 {
			t.Fatalf("exit = %d, want 2", code)
		}
		assertContract(t, env)
		if env["error"].(map[string]any)["code"] != "usage" {
			t.Errorf("error = %v, want usage", env["error"])
		}
	})

	t.Run("unknown snapshot is never substituted", func(t *testing.T) {
		out := filepath.Join(t.TempDir(), "missing.json")
		code, env, _ := runCLI(t, []string{
			"snapshot", "--snapshot", "s9", "--output", out, "--state-dir", dir, handlerURL,
		})
		if code != 1 {
			t.Fatalf("exit = %d, want 1", code)
		}
		if env["error"].(map[string]any)["code"] != "unknown_snapshot" {
			t.Errorf("error = %v, want unknown_snapshot", env["error"])
		}
		if _, err := os.Stat(out); !os.IsNotExist(err) {
			t.Errorf("output file exists after failed export")
		}
	})
}

func TestInboxDoesNotAck(t *testing.T) {
	dir, st, _ := handlerEnv(t)
	publishHandler(t, st, "alice")

	argv := []string{"inbox", "--consumer", "ci", "--state-dir", dir, handlerURL}
	code, env, _ := runCLI(t, argv)
	if code != 0 {
		t.Fatalf("exit = %d, want 0 (%v)", code, env["error"])
	}
	assertContract(t, env)
	events := env["events"].([]any)
	if len(events) != 4 {
		t.Fatalf("events = %d, want 4 (target + thread + review + comment)", len(events))
	}
	first := events[0].(map[string]any)
	if first["id"] != "e1" || first["kind"] != "initial_observation" {
		t.Errorf("first event = %v", first)
	}
	// The target event is author-less; the contract omits the "author" key
	// rather than rendering an empty value.
	if _, hasAuthor := first["author"]; hasAuthor {
		t.Errorf("target event carries an %q key, want omitted", "author")
	}
	if env["has_more"] != false || env["next_cursor"] != nil {
		t.Errorf("has_more/next_cursor = %v/%v, want false/null", env["has_more"], env["next_cursor"])
	}

	// A second read returns the same events: reading acknowledged nothing.
	code, env2, _ := runCLI(t, argv)
	if code != 0 || len(env2["events"].([]any)) != 4 {
		t.Fatalf("second read = exit %d, events %v; reading must not acknowledge", code, env2["events"])
	}
	page, err := st.Inbox(context.Background(), store.InboxInput{
		TargetID: handlerTarget().ID, Account: "alice", Consumer: "ci", Limit: store.MaxInboxLimit,
	})
	if err != nil {
		t.Fatalf("direct inbox: %v", err)
	}
	if len(page.Events) != 4 {
		t.Errorf("stored pending events = %d, want 4", len(page.Events))
	}
}

func TestInboxUsageErrors(t *testing.T) {
	dir, st, _ := handlerEnv(t)
	publishHandler(t, st, "alice")
	base := []string{"inbox", "--consumer", "ci", "--state-dir", dir, handlerURL}

	t.Run("bad limit", func(t *testing.T) {
		for _, raw := range []string{"abc", "0", "300"} {
			code, env, _ := runCLI(t, append(append(append([]string{}, base[:3]...), "--limit", raw), base[3:]...))
			if code != 2 {
				t.Fatalf("limit %q: exit = %d, want 2", raw, code)
			}
			assertContract(t, env)
			if env["error"].(map[string]any)["code"] != "usage" {
				t.Errorf("limit %q: error = %v, want usage", raw, env["error"])
			}
		}
	})

	t.Run("malformed cursor", func(t *testing.T) {
		code, env, _ := runCLI(t, append(append(append([]string{}, base[:3]...), "--after", "!!!"), base[3:]...))
		if code != 2 {
			t.Fatalf("exit = %d, want 2", code)
		}
		if env["error"].(map[string]any)["code"] != "usage" {
			t.Errorf("error = %v, want usage", env["error"])
		}
	})
}

func TestInboxPagination(t *testing.T) {
	dir, st, _ := handlerEnv(t)
	publishHandler(t, st, "alice")

	page1, env1, _ := runCLI(t, []string{
		"inbox", "--consumer", "ci", "--limit", "2", "--state-dir", dir, handlerURL,
	})
	if page1 != 0 || len(env1["events"].([]any)) != 2 || env1["has_more"] != true {
		t.Fatalf("page1 = exit %d, has_more %v, env %v", page1, env1["has_more"], env1["error"])
	}
	cursor := env1["next_cursor"].(string)
	if cursor == "" {
		t.Fatal("next_cursor empty with has_more")
	}
	page2, env2, _ := runCLI(t, []string{
		"inbox", "--consumer", "ci", "--limit", "2", "--after", cursor, "--state-dir", dir, handlerURL,
	})
	if page2 != 0 || len(env2["events"].([]any)) != 2 || env2["has_more"] != false {
		t.Fatalf("page2 = exit %d, has_more %v", page2, env2["has_more"])
	}
	// The two pages must not overlap.
	seen := map[string]bool{}
	for _, e := range env1["events"].([]any) {
		seen[e.(map[string]any)["id"].(string)] = true
	}
	for _, e := range env2["events"].([]any) {
		id := e.(map[string]any)["id"].(string)
		if seen[id] {
			t.Errorf("event %s appears on both pages", id)
		}
	}

	// A cursor from consumer ci is invalid for consumer ci2.
	code, env3, _ := runCLI(t, []string{
		"inbox", "--consumer", "ci2", "--after", cursor, "--state-dir", dir, handlerURL,
	})
	if code != 2 {
		t.Fatalf("cross-consumer cursor: exit = %d, want 2", code)
	}
	if env3["error"].(map[string]any)["code"] != "usage" {
		t.Errorf("cross-consumer cursor error = %v, want usage", env3["error"])
	}
}

func TestInboxIDsOnly(t *testing.T) {
	dir, st, _ := handlerEnv(t)
	publishHandler(t, st, "alice")

	argv := []string{"inbox", "--consumer", "ci", "--ids-only", "--state-dir", dir, handlerURL}
	code, env, _ := runCLI(t, argv)
	if code != 0 {
		t.Fatalf("exit = %d, want 0 (%v)", code, env["error"])
	}
	assertContract(t, env)
	raw, ok := env["events"].([]any)
	if !ok || len(raw) != 4 {
		t.Fatalf("events = %v, want four ID strings", env["events"])
	}
	want := []string{"e1", "e2", "e3", "e4"}
	for i, e := range raw {
		id, isStr := e.(string)
		if !isStr || id != want[i] {
			t.Errorf("events[%d] = %v, want %q", i, e, want[i])
		}
	}
	if env["has_more"] != false || env["next_cursor"] != nil {
		t.Errorf("has_more/next_cursor = %v/%v, want false/null", env["has_more"], env["next_cursor"])
	}

	// --ids-only acknowledges nothing, like the default rendering.
	code, env2, _ := runCLI(t, argv)
	if code != 0 || len(env2["events"].([]any)) != 4 {
		t.Fatalf("second read = exit %d, events %v; reading must not acknowledge", code, env2["events"])
	}
	page, err := st.Inbox(context.Background(), store.InboxInput{
		TargetID: handlerTarget().ID, Account: "alice", Consumer: "ci", Limit: store.MaxInboxLimit,
	})
	if err != nil {
		t.Fatalf("direct inbox: %v", err)
	}
	if len(page.Events) != 4 {
		t.Errorf("stored pending events = %d, want 4", len(page.Events))
	}
}

// TestInboxIncludeSelf: default delivery excludes the stream's own account's
// self-authored objects; --include-self restores them, while the legacy
// --exclude-self spelling stays accepted as a no-op. The contract holds in
// both.
func TestInboxIncludeSelf(t *testing.T) {
	dir, st, _ := handlerEnv(t)
	publishMixedHandler(t, st, "alice")

	t.Run("default excludes own objects", func(t *testing.T) {
		code, env, _ := runCLI(t, []string{"inbox", "--consumer", "ci", "--state-dir", dir, handlerURL})
		if code != 0 {
			t.Fatalf("exit = %d, want 0 (%v)", code, env["error"])
		}
		assertContract(t, env)
		events := env["events"].([]any)
		// 1 target + 3 rev-authored (thread, review, comment) = 4
		if len(events) != 4 {
			t.Fatalf("events = %d, want 4 (target + rev objects)", len(events))
		}
		for _, e := range events {
			if a, ok := e.(map[string]any)["author"].(string); ok && a == "alice" {
				t.Errorf("event has author alice, want filtered")
			}
		}
	})

	t.Run("--include-self restores own objects", func(t *testing.T) {
		code, env, _ := runCLI(t, []string{"inbox", "--consumer", "ci", "--include-self", "--state-dir", dir, handlerURL})
		if code != 0 {
			t.Fatalf("exit = %d, want 0 (%v)", code, env["error"])
		}
		assertContract(t, env)
		events := env["events"].([]any)
		// 1 target + 3 own + 3 rev (threads, reviews, comments) = 7
		if len(events) != 7 {
			t.Fatalf("events = %d, want 7 (target + all objects)", len(events))
		}
		var hasOwn bool
		for _, e := range events {
			if a, ok := e.(map[string]any)["author"].(string); ok && a == "alice" {
				hasOwn = true
			}
		}
		if !hasOwn {
			t.Error("--include-self did not restore the account's own objects")
		}
	})

	t.Run("--exclude-self is an accepted no-op", func(t *testing.T) {
		code, env, _, stderr := runCLIStd(t, []string{"inbox", "--consumer", "ci", "--exclude-self", "--state-dir", dir, handlerURL})
		if code != 0 {
			t.Fatalf("exit = %d, want 0 (%v)", code, env["error"])
		}
		assertContract(t, env)
		if !strings.Contains(stderr, "--exclude-self is deprecated") {
			t.Errorf("stderr = %q, want the deprecation notice", stderr)
		}
		events := env["events"].([]any)
		if len(events) != 4 {
			t.Fatalf("events = %d, want 4 (same as the default)", len(events))
		}
		for _, e := range events {
			if a, ok := e.(map[string]any)["author"].(string); ok && a == "alice" {
				t.Errorf("event has author alice; --exclude-self must not opt in")
			}
		}
	})

	t.Run("--include-self wins over --exclude-self", func(t *testing.T) {
		code, env, _ := runCLI(t, []string{"inbox", "--consumer", "ci", "--exclude-self", "--include-self", "--state-dir", dir, handlerURL})
		if code != 0 {
			t.Fatalf("exit = %d, want 0 (%v)", code, env["error"])
		}
		assertContract(t, env)
		if n := len(env["events"].([]any)); n != 7 {
			t.Fatalf("events = %d, want 7 (target + all objects)", n)
		}
	})
}

// TestIssueTargetLocalSurface: an issue URL resolves to a target whose
// stream carries conversation comments only. The envelope reports a null
// observed head, the default self filter still applies to the account's own
// comments, and ack drains delivery as it does for a pull request.
func TestIssueTargetLocalSurface(t *testing.T) {
	dir, st, _ := handlerEnv(t)
	const issueURL = "https://github.com/owner/name/issues/9"
	target, err := github.ParseTarget(issueURL)
	if err != nil {
		t.Fatalf("ParseTarget: %v", err)
	}
	if !target.IsIssue() {
		t.Fatalf("target kind = %q, want an issue target", target.Kind)
	}
	if _, err := st.Publish(context.Background(), store.PublishInput{
		Target:  target,
		Account: "alice",
		Snapshot: &forge.Snapshot{
			CollectedStart: handlerBaseTime.Add(-time.Minute),
			CollectedEnd:   handlerBaseTime,
			Comments: []forge.Comment{
				{ID: "11", Author: "alice", Body: "proposal v2"},
				{ID: "12", Author: "rev", Body: "accepted"},
			},
		},
	}); err != nil {
		t.Fatalf("publish: %v", err)
	}

	base := []string{"inbox", "--consumer", "ci", "--state-dir", dir, issueURL}
	code, env, _ := runCLI(t, base)
	if code != 0 {
		t.Fatalf("exit = %d, want 0 (%v)", code, env["error"])
	}
	assertContract(t, env)
	if env["observed_head"] != nil || env["expected_head"] != nil {
		t.Errorf("observed_head/expected_head = %v/%v, want null/null", env["observed_head"], env["expected_head"])
	}
	if id := env["target"].(map[string]any)["id"]; id != target.ID {
		t.Errorf("target.id = %v, want %s", id, target.ID)
	}
	counts := env["snapshot"].(map[string]any)["object_counts"].(map[string]any)
	if counts["comment"].(float64) != 2 || counts["thread"].(float64) != 0 || counts["review"].(float64) != 0 {
		t.Errorf("object_counts = %v, want 2 comments and nothing else", counts)
	}

	// 1 target initial observation plus rev's comment; alice's own comment is
	// filtered by default.
	events := env["events"].([]any)
	if len(events) != 2 {
		t.Fatalf("events = %d, want 2 (target + rev comment)", len(events))
	}
	if kind := events[0].(map[string]any)["object_kind"]; kind != "target" {
		t.Errorf("first event object_kind = %v, want target", kind)
	}
	last := events[1].(map[string]any)
	if last["object_kind"] != "comment" || last["author"] != "rev" || last["object_id"] != "12" {
		t.Errorf("comment event = %v", last)
	}

	t.Run("--include-self delivers own comments", func(t *testing.T) {
		code, env, _ := runCLI(t, []string{"inbox", "--consumer", "self", "--include-self", "--state-dir", dir, issueURL})
		if code != 0 {
			t.Fatalf("exit = %d, want 0 (%v)", code, env["error"])
		}
		if n := len(env["events"].([]any)); n != 3 {
			t.Errorf("events = %d, want 3 (target + both comments)", n)
		}
	})

	t.Run("ack drains the delivered events", func(t *testing.T) {
		ids := make([]string, 0, len(events))
		for _, e := range events {
			ids = append(ids, e.(map[string]any)["id"].(string))
		}
		withStdin(t, strings.Join(ids, "\n"))
		code, env, _ := runCLI(t, []string{"ack", "--consumer", "ci", "--events-from", "-", "--state-dir", dir, issueURL})
		if code != 0 {
			t.Fatalf("ack exit = %d, want 0 (%v)", code, env["error"])
		}
		code, env, _ = runCLI(t, base)
		if code != 0 {
			t.Fatalf("inbox exit = %d, want 0", code)
		}
		if n := len(env["events"].([]any)); n != 0 {
			t.Errorf("pending events after ack = %d, want 0", n)
		}
	})
}

// TestInboxSkipEmptyReviews: empty COMMENTED review containers are delivered
// by default; --skip-empty-reviews skips them at delivery while reviews with
// content or decision states still deliver.
func TestInboxSkipEmptyReviews(t *testing.T) {
	dir, st, _ := handlerEnv(t)
	snap := &forge.Snapshot{
		Head:           "headA",
		CollectedStart: handlerBaseTime.Add(-time.Minute),
		CollectedEnd:   handlerBaseTime,
		Threads:        []forge.Thread{{ID: "t1", Author: "rev", Body: "fix this", Path: "a.go"}},
		Reviews: []forge.Review{
			{ID: "r1", Author: "rev", Body: "", State: "COMMENTED"},
			{ID: "r2", Author: "rev", Body: "", State: "APPROVED"},
			{ID: "r3", Author: "rev", Body: "real content", State: "COMMENTED"},
		},
	}
	if _, err := st.Publish(context.Background(), store.PublishInput{
		Target: handlerTarget(), Account: "alice", Snapshot: snap,
	}); err != nil {
		t.Fatalf("publish: %v", err)
	}

	t.Run("default delivers empty reviews", func(t *testing.T) {
		code, env, _ := runCLI(t, []string{"inbox", "--consumer", "ci", "--state-dir", dir, handlerURL})
		if code != 0 {
			t.Fatalf("exit = %d, want 0 (%v)", code, env["error"])
		}
		assertContract(t, env)
		events := env["events"].([]any)
		// 1 target + 1 thread + 3 reviews = 5.
		if len(events) != 5 {
			t.Fatalf("events = %d, want 5 (target + thread + reviews)", len(events))
		}
		var hasR1 bool
		for _, e := range events {
			if m, ok := e.(map[string]any); ok && m["object_id"] == "r1" {
				hasR1 = true
			}
		}
		if !hasR1 {
			t.Error("empty review r1 not delivered by default")
		}
	})

	t.Run("--skip-empty-reviews skips empty COMMENTED containers", func(t *testing.T) {
		code, env, _ := runCLI(t, []string{"inbox", "--consumer", "ci", "--skip-empty-reviews", "--state-dir", dir, handlerURL})
		if code != 0 {
			t.Fatalf("exit = %d, want 0 (%v)", code, env["error"])
		}
		assertContract(t, env)
		events := env["events"].([]any)
		// r1 (empty COMMENTED) skipped: 1 target + 1 thread + r2 + r3 = 4.
		if len(events) != 4 {
			t.Fatalf("events = %d, want 4 (target + thread + r2 + r3)", len(events))
		}
		for _, e := range events {
			if m, ok := e.(map[string]any); ok && m["object_id"] == "r1" {
				t.Error("empty review r1 delivered under --skip-empty-reviews")
			}
		}
	})
}

// TestWaitSkipHeadChanged: target head_changed events are delivered by

// default; --skip-head-changed skips them at delivery while feedback events

// still deliver.

func TestWaitSkipHeadChanged(t *testing.T) {

	dir, st, _ := handlerEnv(t)

	snap := func(head string, end time.Time) *forge.Snapshot {

		return &forge.Snapshot{

			Head: head,

			CollectedStart: handlerBaseTime.Add(-time.Minute),

			CollectedEnd: end,

			Threads: []forge.Thread{{ID: "t1", Author: "rev", Body: "fix this", Path: "a.go"}},
		}

	}

	for _, p := range []struct {
		head string

		end time.Time
	}{{"headA", handlerBaseTime}, {"headB", handlerBaseTime.Add(time.Minute)}} {

		if _, err := st.Publish(context.Background(), store.PublishInput{

			Target: handlerTarget(), Account: "alice", Snapshot: snap(p.head, p.end),
		}); err != nil {

			t.Fatalf("publish: %v", err)

		}

	}

	t.Run("default delivers the head_changed event", func(t *testing.T) {

		code, env, _ := runCLI(t, []string{"wait", "--consumer", "ci", "--state-dir", dir, handlerURL})

		if code != 0 {

			t.Fatalf("exit = %d, want 0 (%v)", code, env["error"])

		}

		assertContract(t, env)

		events := env["events"].([]any)

		// 1 target initial + 1 thread + 1 head_changed = 3.

		if len(events) != 3 {

			t.Fatalf("events = %d, want 3 (target + thread + head_changed)", len(events))

		}

		var hasHead bool

		for _, e := range events {

			if m, ok := e.(map[string]any); ok && m["kind"] == "head_changed" && m["object_kind"] == "target" {

				hasHead = true

			}

		}

		if !hasHead {

			t.Error("head_changed event not delivered by default")

		}

	})

	t.Run("--skip-head-changed skips the head_changed event", func(t *testing.T) {

		code, env, _ := runCLI(t, []string{"wait", "--consumer", "ci", "--skip-head-changed", "--state-dir", dir, handlerURL})

		if code != 0 {

			t.Fatalf("exit = %d, want 0 (%v)", code, env["error"])

		}

		assertContract(t, env)

		events := env["events"].([]any)

		// head_changed skipped: 1 target + 1 thread = 2.

		if len(events) != 2 {

			t.Fatalf("events = %d, want 2 (target + thread)", len(events))

		}

		for _, e := range events {

			if m, ok := e.(map[string]any); ok && m["kind"] == "head_changed" && m["object_kind"] == "target" {

				t.Error("head_changed event delivered under --skip-head-changed")

			}

		}

	})

}

func TestAckRejectsUnknownID(t *testing.T) {
	dir, st, _ := handlerEnv(t)
	publishHandler(t, st, "alice")

	// One known ID plus one unknown ID rejects the whole request.
	code, env, _ := runCLI(t, []string{
		"ack", "--consumer", "ci", "--event=e1", "--event=e999", "--state-dir", dir, handlerURL,
	})
	if code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	assertContract(t, env)
	if env["error"].(map[string]any)["code"] != "unknown_event" {
		t.Errorf("error = %v, want unknown_event", env["error"])
	}
	// Nothing was acknowledged.
	page, err := st.Inbox(context.Background(), store.InboxInput{
		TargetID: handlerTarget().ID, Account: "alice", Consumer: "ci", Limit: store.MaxInboxLimit,
	})
	if err != nil {
		t.Fatalf("direct inbox: %v", err)
	}
	if len(page.Events) != 4 {
		t.Fatalf("pending events = %d, want 4 after rejected ack", len(page.Events))
	}

	// The valid request succeeds and is idempotent.
	code, env, _ = runCLI(t, []string{
		"ack", "--consumer", "ci", "--event=e1", "--event=e1", "--state-dir", dir, handlerURL,
	})
	if code != 0 {
		t.Fatalf("exit = %d, want 0 (%v)", code, env["error"])
	}
	if env["status"] != "ok" {
		t.Errorf("status = %v, want ok", env["status"])
	}
	page, err = st.Inbox(context.Background(), store.InboxInput{
		TargetID: handlerTarget().ID, Account: "alice", Consumer: "ci", Limit: store.MaxInboxLimit,
	})
	if err != nil {
		t.Fatalf("direct inbox: %v", err)
	}
	if len(page.Events) != 3 {
		t.Errorf("pending events = %d, want 3 after acking e1", len(page.Events))
	}
}

func TestWaitInvalidConsumerIsUsage(t *testing.T) {
	dir, st, _ := handlerEnv(t)
	publishHandler(t, st, "alice")

	// A stored stream means the backlog inbox check runs before any
	// authentication, so the pinned-pattern rejection surfaces immediately.
	// The deadline must outlive store setup (open + account resolution);
	// the invalid consumer is rejected at the inbox check, so the wait
	// returns well before the deadline rather than waiting it out.
	code, env, _ := runCLI(t, []string{
		"wait", "--timeout", "5s", "--consumer", "bad name!", "--state-dir", dir, handlerURL,
	})
	if code != 2 {
		t.Fatalf("exit = %d, want 2 (%v)", code, env["error"])
	}
	assertContract(t, env)
	if env["error"].(map[string]any)["code"] != "usage" {
		t.Errorf("error = %v, want usage", env["error"])
	}
}

func TestAckUsageErrors(t *testing.T) {
	dir, st, _ := handlerEnv(t)
	publishHandler(t, st, "alice")
	tests := []struct {
		name string
		argv []string
	}{
		{"missing consumer", []string{"ack", "--event", "e1", "--state-dir", dir, handlerURL}},
		{"missing events", []string{"ack", "--consumer", "ci", "--state-dir", dir, handlerURL}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, env, _ := runCLI(t, tc.argv)
			if code != 2 {
				t.Fatalf("exit = %d, want 2", code)
			}
			if env["error"].(map[string]any)["code"] != "usage" {
				t.Errorf("error = %v, want usage", env["error"])
			}
		})
	}
}

// withStdin substitutes the package stdin reader for --events-from -.
func withStdin(t *testing.T, s string) {
	t.Helper()
	prev := stdin
	stdin = strings.NewReader(s)
	t.Cleanup(func() { stdin = prev })
}

// pendingCount returns the stream's stored pending event count.
func pendingCount(t *testing.T, st *store.Store) int {
	t.Helper()
	page, err := st.Inbox(context.Background(), store.InboxInput{
		TargetID: handlerTarget().ID, Account: "alice", Consumer: "ci", Limit: store.MaxInboxLimit,
	})
	if err != nil {
		t.Fatalf("direct inbox: %v", err)
	}
	return len(page.Events)
}

// assertAckReceipt checks the receipt echoes exactly the acknowledged IDs.
func assertAckReceipt(t *testing.T, env map[string]any, want ...string) {
	t.Helper()
	raw, ok := env["events"].([]any)
	if !ok || len(raw) != len(want) {
		t.Fatalf("events = %v, want %v", env["events"], want)
	}
	for i, w := range want {
		if raw[i] != w {
			t.Errorf("events[%d] = %v, want %q", i, raw[i], w)
		}
	}
}

func TestAckMalformedIDIsUsage(t *testing.T) {
	dir, st, _ := handlerEnv(t)
	publishHandler(t, st, "alice")
	tests := []struct {
		name    string
		argv    []string
		stdin   string
		wantMsg string
	}{
		{"embedded flag", []string{"ack", "--consumer", "ci", "--event=e3\n--event=e4", "--state-dir", dir, handlerURL}, "", "e3\\n--event=e4"},
		{"internal whitespace", []string{"ack", "--consumer", "ci", "--event=e3 e4", "--state-dir", dir, handlerURL}, "", "e3 e4"},
		{"flag-shaped value", []string{"ack", "--consumer", "ci", "--event=--event=e4", "--state-dir", dir, handlerURL}, "", "--event=e4"},
		{"missing digits", []string{"ack", "--consumer", "ci", "--event=e", "--state-dir", dir, handlerURL}, "", "e"},
		{"negative digits", []string{"ack", "--consumer", "ci", "--event=e-3", "--state-dir", dir, handlerURL}, "", "e-3"},
		{"stdin malformed", []string{"ack", "--consumer", "ci", "--events-from", "-", "--state-dir", dir, handlerURL}, "e1\nbogus\n", "bogus"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.stdin != "" {
				withStdin(t, tc.stdin)
			}
			code, env, _ := runCLI(t, tc.argv)
			if code != 2 {
				t.Fatalf("exit = %d, want 2 (%v)", code, env["error"])
			}
			assertContract(t, env)
			errMap := env["error"].(map[string]any)
			if errMap["code"] != "usage" {
				t.Errorf("error = %v, want usage", errMap)
			}
			if msg, _ := errMap["message"].(string); !strings.Contains(msg, tc.wantMsg) || !strings.Contains(msg, "e<digits>") {
				t.Errorf("message %q does not contain offending ID %q and expected form e<digits>", msg, tc.wantMsg)
			}
		})
	}
}

func TestAckCommaSeparatedIDs(t *testing.T) {
	dir, st, _ := handlerEnv(t)
	publishHandler(t, st, "alice")

	code, env, _ := runCLI(t, []string{
		"ack", "--consumer", "ci", "--event=e1,e2", "--state-dir", dir, handlerURL,
	})
	if code != 0 {
		t.Fatalf("exit = %d, want 0 (%v)", code, env["error"])
	}
	assertContract(t, env)
	if env["status"] != "ok" {
		t.Errorf("status = %v, want ok", env["status"])
	}
	assertAckReceipt(t, env, "e1", "e2")
	if n := pendingCount(t, st); n != 2 {
		t.Errorf("pending events = %d, want 2 after comma ack", n)
	}
}

func TestAckCommaIDsDedupe(t *testing.T) {
	dir, st, _ := handlerEnv(t)
	publishHandler(t, st, "alice")

	code, env, _ := runCLI(t, []string{
		"ack", "--consumer", "ci", "--event=e1,e1", "--event=e1", "--state-dir", dir, handlerURL,
	})
	if code != 0 {
		t.Fatalf("exit = %d, want 0 (%v)", code, env["error"])
	}
	assertAckReceipt(t, env, "e1")
	if n := pendingCount(t, st); n != 3 {
		t.Errorf("pending events = %d, want 3 after deduped ack", n)
	}
}

func TestAckEventWhitespaceAndEmptySegments(t *testing.T) {
	dir, st, _ := handlerEnv(t)
	publishHandler(t, st, "alice")

	// Leading/trailing whitespace and empty segments are dropped; only
	// the real IDs are acknowledged.
	code, env, _ := runCLI(t, []string{
		"ack", "--consumer", "ci", "--event= e1 ,,e2 ", "--state-dir", dir, handlerURL,
	})
	if code != 0 {
		t.Fatalf("exit = %d, want 0 (%v)", code, env["error"])
	}
	assertContract(t, env)
	assertAckReceipt(t, env, "e1", "e2")
	if n := pendingCount(t, st); n != 2 {
		t.Errorf("pending events = %d, want 2 after whitespace/empty ack", n)
	}
}

func TestAckEventsFromStdin(t *testing.T) {
	t.Run("one id per line", func(t *testing.T) {
		dir, st, _ := handlerEnv(t)
		publishHandler(t, st, "alice")
		withStdin(t, "e1\ne2\n")

		code, env, _ := runCLI(t, []string{
			"ack", "--consumer", "ci", "--events-from", "-", "--state-dir", dir, handlerURL,
		})
		if code != 0 {
			t.Fatalf("exit = %d, want 0 (%v)", code, env["error"])
		}
		assertContract(t, env)
		assertAckReceipt(t, env, "e1", "e2")
		if n := pendingCount(t, st); n != 2 {
			t.Errorf("pending events = %d, want 2 after stdin ack", n)
		}
	})

	t.Run("json array", func(t *testing.T) {
		dir, st, _ := handlerEnv(t)
		publishHandler(t, st, "alice")
		withStdin(t, `["e1", "e2"]`)

		code, env, _ := runCLI(t, []string{
			"ack", "--consumer", "ci", "--events-from", "-", "--state-dir", dir, handlerURL,
		})
		if code != 0 {
			t.Fatalf("exit = %d, want 0 (%v)", code, env["error"])
		}
		assertAckReceipt(t, env, "e1", "e2")
		if n := pendingCount(t, st); n != 2 {
			t.Errorf("pending events = %d, want 2 after json array ack", n)
		}
	})

	t.Run("inbox ids-only envelope", func(t *testing.T) {
		dir, st, _ := handlerEnv(t)
		publishHandler(t, st, "alice")
		// The full --ids-only envelope is consumed directly.
		_, _, inboxStdout, _ := runCLIStd(t, []string{
			"inbox", "--consumer", "ci", "--ids-only", "--state-dir", dir, handlerURL,
		})
		withStdin(t, inboxStdout)

		code, env, _ := runCLI(t, []string{
			"ack", "--consumer", "ci", "--events-from", "-", "--state-dir", dir, handlerURL,
		})
		if code != 0 {
			t.Fatalf("exit = %d, want 0 (%v)", code, env["error"])
		}
		assertAckReceipt(t, env, "e1", "e2", "e3", "e4")
		if n := pendingCount(t, st); n != 0 {
			t.Errorf("pending events = %d, want 0 after envelope ack", n)
		}
	})

	t.Run("blank line amid ids", func(t *testing.T) {
		dir, st, _ := handlerEnv(t)
		publishHandler(t, st, "alice")
		withStdin(t, "e1\n\ne2\n")

		code, env, _ := runCLI(t, []string{
			"ack", "--consumer", "ci", "--events-from", "-", "--state-dir", dir, handlerURL,
		})
		if code != 0 {
			t.Fatalf("exit = %d, want 0 (%v)", code, env["error"])
		}
		assertContract(t, env)
		assertAckReceipt(t, env, "e1", "e2")
		if n := pendingCount(t, st); n != 2 {
			t.Errorf("pending events = %d, want 2 after blank-line ack", n)
		}
	})
}

func TestAckEventsFromEventRecords(t *testing.T) {
	t.Run("full inbox records envelope", func(t *testing.T) {
		// The exact pipeline from the issue: inbox (default full records)
		// piped straight into ack, with no --ids-only step.
		dir, st, _ := handlerEnv(t)
		publishHandler(t, st, "alice")
		_, _, inboxStdout, _ := runCLIStd(t, []string{
			"inbox", "--consumer", "ci", "--state-dir", dir, handlerURL,
		})
		withStdin(t, inboxStdout)

		code, env, _ := runCLI(t, []string{
			"ack", "--consumer", "ci", "--events-from", "-", "--state-dir", dir, handlerURL,
		})
		if code != 0 {
			t.Fatalf("exit = %d, want 0 (%v)", code, env["error"])
		}
		assertContract(t, env)
		assertAckReceipt(t, env, "e1", "e2", "e3", "e4")
		if n := pendingCount(t, st); n != 0 {
			t.Errorf("pending events = %d, want 0 after records envelope ack", n)
		}
	})

	t.Run("full wait records envelope", func(t *testing.T) {
		// The wait half of the same pipeline: wait --json piped straight
		// into ack, with no --ids-only step.
		dir, st, _ := handlerEnv(t)
		publishHandler(t, st, "alice")
		_, _, waitStdout, _ := runCLIStd(t, []string{
			"wait", "--json", "--timeout", "5s", "--consumer", "ci", "--state-dir", dir, handlerURL,
		})
		withStdin(t, waitStdout)

		code, env, _ := runCLI(t, []string{
			"ack", "--consumer", "ci", "--events-from", "-", "--state-dir", dir, handlerURL,
		})
		if code != 0 {
			t.Fatalf("exit = %d, want 0 (%v)", code, env["error"])
		}
		assertContract(t, env)
		assertAckReceipt(t, env, "e1", "e2", "e3", "e4")
		if n := pendingCount(t, st); n != 0 {
			t.Errorf("pending events = %d, want 0 after wait envelope ack", n)
		}
	})

	t.Run("bare array of event records", func(t *testing.T) {
		dir, st, _ := handlerEnv(t)
		publishHandler(t, st, "alice")
		withStdin(t, `[ {"id": "e1", "kind": "revision"}, {"id": "e2", "kind": "revision"} ]`)

		code, env, _ := runCLI(t, []string{
			"ack", "--consumer", "ci", "--events-from", "-", "--state-dir", dir, handlerURL,
		})
		if code != 0 {
			t.Fatalf("exit = %d, want 0 (%v)", code, env["error"])
		}
		assertAckReceipt(t, env, "e1", "e2")
		if n := pendingCount(t, st); n != 2 {
			t.Errorf("pending events = %d, want 2 after records array ack", n)
		}
	})

	t.Run("mixed IDs and records", func(t *testing.T) {
		dir, st, _ := handlerEnv(t)
		publishHandler(t, st, "alice")
		withStdin(t, `["e1", {"id": "e2"}]`)

		code, env, _ := runCLI(t, []string{
			"ack", "--consumer", "ci", "--events-from", "-", "--state-dir", dir, handlerURL,
		})
		if code != 0 {
			t.Fatalf("exit = %d, want 0 (%v)", code, env["error"])
		}
		assertAckReceipt(t, env, "e1", "e2")
		if n := pendingCount(t, st); n != 2 {
			t.Errorf("pending events = %d, want 2 after mixed ack", n)
		}
	})
}

func TestAckEventsFromCombinedWithEventFlag(t *testing.T) {
	dir, st, _ := handlerEnv(t)
	publishHandler(t, st, "alice")
	withStdin(t, "e2\n")

	code, env, _ := runCLI(t, []string{
		"ack", "--consumer", "ci", "--event=e1", "--events-from", "-", "--state-dir", dir, handlerURL,
	})
	if code != 0 {
		t.Fatalf("exit = %d, want 0 (%v)", code, env["error"])
	}
	assertContract(t, env)
	assertAckReceipt(t, env, "e1", "e2")
	if n := pendingCount(t, st); n != 2 {
		t.Errorf("pending events = %d, want 2 after combined ack", n)
	}
}

func TestAckEventsFromUsageErrors(t *testing.T) {
	dir, st, _ := handlerEnv(t)
	publishHandler(t, st, "alice")
	tests := []struct {
		name    string
		stdin   string
		argv    []string
		wantMsg string
	}{
		{"empty stdin", "", []string{
			"ack", "--consumer", "ci", "--events-from", "-", "--state-dir", dir, handlerURL,
		}, "read no event IDs from stdin"},
		{"blank stdin", "\n  \n", []string{
			"ack", "--consumer", "ci", "--events-from", "-", "--state-dir", dir, handlerURL,
		}, "read no event IDs from stdin"},
		{"zero-id json array", "[]", []string{
			"ack", "--consumer", "ci", "--events-from", "-", "--state-dir", dir, handlerURL,
		}, "read no event IDs from stdin"},
		{"array item that is neither an ID string nor a record", "[\"e1\", 2]", []string{
			"ack", "--consumer", "ci", "--events-from", "-", "--state-dir", dir, handlerURL,
		}, "neither an ID string nor an event record"},
		{"record without id", `{"events":[{"id":"e1"},{"kind":"revision"}]}`, []string{
			"ack", "--consumer", "ci", "--events-from", "-", "--state-dir", dir, handlerURL,
		}, `record without an "id" field`},
		{"record with non-string id", `{"events":[{"id":1}]}`, []string{
			"ack", "--consumer", "ci", "--events-from", "-", "--state-dir", dir, handlerURL,
		}, `"id" is not a string`},
		{"array item without id field", `["e1", {"kind":"revision"}]`, []string{
			"ack", "--consumer", "ci", "--events-from", "-", "--state-dir", dir, handlerURL,
		}, `record without an "id" field`},
		{"non-stdin value", "e1\n", []string{
			"ack", "--consumer", "ci", "--events-from", "file.txt", "--state-dir", dir, handlerURL,
		}, "only supports '-' (stdin)"},
		{"truncated json array", `[{"id":"e1",`, []string{
			"ack", "--consumer", "ci", "--events-from", "-", "--state-dir", dir, handlerURL,
		}, "not a JSON array of IDs or event records"},
		{"truncated envelope", `{"events":["e1",`, []string{
			"ack", "--consumer", "ci", "--events-from", "-", "--state-dir", dir, handlerURL,
		}, "not a result envelope"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			withStdin(t, tc.stdin)
			code, env, _ := runCLI(t, tc.argv)
			if code != 2 {
				t.Fatalf("exit = %d, want 2 (%v)", code, env["error"])
			}
			if env["error"].(map[string]any)["code"] != "usage" {
				t.Errorf("error = %v, want usage", env["error"])
			}
			if msg, _ := env["error"].(map[string]any)["message"].(string); !strings.Contains(msg, tc.wantMsg) {
				t.Errorf("message %q does not contain %q", msg, tc.wantMsg)
			}
		})
	}
}

func TestAckEventsFromTruncatedEnvelope(t *testing.T) {
	dir, st, _ := handlerEnv(t)
	publishHandler(t, st, "alice")
	withStdin(t, `{"events":["e1","e2"],"has_more":true}`)

	code, env, _ := runCLI(t, []string{
		"ack", "--consumer", "ci", "--events-from", "-", "--state-dir", dir, handlerURL,
	})
	if code != 2 {
		t.Fatalf("exit = %d, want 2 (%v)", code, env["error"])
	}
	if env["error"].(map[string]any)["code"] != "usage" {
		t.Errorf("error = %v, want usage", env["error"])
	}
	if msg, _ := env["error"].(map[string]any)["message"].(string); !strings.Contains(msg, "has_more: true") || !strings.Contains(msg, "rerun") || !strings.Contains(msg, "--limit") {
		t.Errorf("error message = %q, want has_more: true and paging guidance", msg)
	}
	// Nothing was acknowledged.
	if n := pendingCount(t, st); n != 4 {
		t.Errorf("pending events = %d, want 4 after rejected truncated ack", n)
	}
}

func TestAckJSONFormsDropEmptyIDs(t *testing.T) {
	dir, st, _ := handlerEnv(t)
	publishHandler(t, st, "alice")
	withStdin(t, `["e1", ""]`)

	code, env, _ := runCLI(t, []string{
		"ack", "--consumer", "ci", "--events-from", "-", "--state-dir", dir, handlerURL,
	})
	if code != 0 {
		t.Fatalf("exit = %d, want 0 (%v)", code, env["error"])
	}
	assertContract(t, env)
	// The empty entry is dropped like a blank line, not forwarded to the store.
	assertAckReceipt(t, env, "e1")
	if n := pendingCount(t, st); n != 3 {
		t.Errorf("pending events = %d, want 3 after empty-entry json ack", n)
	}
}

func TestAckEventsFromDedupesAgainstEventFlag(t *testing.T) {
	dir, st, _ := handlerEnv(t)
	publishHandler(t, st, "alice")
	// e1 arrives on both --event and stdin; the receipt and the pending
	// count must reflect one acknowledgement of each ID.
	withStdin(t, "e1\ne2\n")

	code, env, _ := runCLI(t, []string{
		"ack", "--consumer", "ci", "--event=e1", "--events-from", "-", "--state-dir", dir, handlerURL,
	})
	if code != 0 {
		t.Fatalf("exit = %d, want 0 (%v)", code, env["error"])
	}
	assertContract(t, env)
	assertAckReceipt(t, env, "e1", "e2")
	if n := pendingCount(t, st); n != 2 {
		t.Errorf("pending events = %d, want 2 after cross-source dedupe ack", n)
	}
}

func TestAckEventFlagWithEmptyStdinIsUsageError(t *testing.T) {
	dir, st, _ := handlerEnv(t)
	publishHandler(t, st, "alice")
	// The explicit stdin form is validated on its own: empty stdin is a
	// usage error even when --event supplied valid IDs.
	withStdin(t, "")

	code, env, _ := runCLI(t, []string{
		"ack", "--consumer", "ci", "--event=e1", "--events-from", "-", "--state-dir", dir, handlerURL,
	})
	if code != 2 {
		t.Fatalf("exit = %d, want 2 (%v)", code, env["error"])
	}
	if env["error"].(map[string]any)["code"] != "usage" {
		t.Errorf("error = %v, want usage", env["error"])
	}
	// Nothing was acknowledged, including the valid --event ID.
	if n := pendingCount(t, st); n != 4 {
		t.Errorf("pending events = %d, want 4 after rejected empty-stdin ack", n)
	}
}

func TestWaitStatusLineOnStderr(t *testing.T) {
	dir, st, _ := handlerEnv(t)
	publishHandler(t, st, "alice")

	code, env, _, stderr := runCLIStd(t, []string{
		"wait", "--timeout", "5s", "--consumer", "ci", "--state-dir", dir, handlerURL,
	})
	if code != 0 {
		t.Fatalf("exit = %d (%v)", code, env["error"])
	}
	if env["status"] != "events" {
		t.Fatalf("status = %v, want events", env["status"])
	}
	want := "git-feedback wait: status=events events=4 has_more=false\n"
	if !strings.Contains(stderr, want) {
		t.Errorf("stderr = %q, want it to contain %q", stderr, want)
	}
}

func TestReconcileContentionClassification(t *testing.T) {
	if !reconcileContention(&store.Error{Code: store.CodeLeaseBusy, Message: "lease for github.com/sdougbrown is live"}) {
		t.Error("lease_busy must classify as contention")
	}
	if !reconcileContention(&store.Error{Code: store.CodeStore, Message: "acquire lease: database is locked (5) (SQLITE_BUSY)"}) {
		t.Error("a raw SQLITE_BUSY lease failure must classify as contention")
	}
	if reconcileContention(&store.Error{Code: store.CodeStore, Message: "read stream: something else"}) {
		t.Error("a plain store error is not contention")
	}
	if reconcileContention(&store.Error{Code: store.CodeStoreCorrupt, Message: "corrupt"}) {
		t.Error("corruption is not contention")
	}
	if reconcileContention(errors.New("no store error here")) {
		t.Error("non-store errors are not contention")
	}
}

// A store write lock held past the busy timeout makes the lease acquisition
// fail with a lock error. The contention branch must classify it as the
// retryable busy envelope (exit 0), not a store_error envelope.
func TestReconcileLockContentionMapsToBusyEnvelope(t *testing.T) {
	dir, _, _ := handlerEnv(t)

	raw, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "feedback.db")+"?_txlock=immediate&_pragma=busy_timeout(1000)&_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	tx, err := raw.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`INSERT INTO leases (host, account, token, expiry_ms) VALUES ('github.com', '', 'holder', 9e12)`); err != nil {
		t.Fatal(err)
	}
	// Hold the write lock well past the store's busy timeout (5s) while
	// reconcile runs, so the lock is guaranteed held for the entire wait
	// even if the test process is descheduled. The rollback happens after
	// the assertions; the deferred raw.Close cleans up the rest.
	code, env, _ := runCLI(t, []string{"reconcile", "--state-dir", dir, handlerURL})
	if code != 0 {
		tx.Rollback()
		t.Fatalf("exit = %d, want 0 (%v)", code, env["error"])
	}
	assertContract(t, env)
	if env["status"] != "busy" {
		tx.Rollback()
		t.Errorf("status = %v, want busy (lock contention, not store_error)", env["status"])
	}
	if env["error"] != nil {
		tx.Rollback()
		t.Errorf("error = %v, want null for a busy envelope", env["error"])
	}
	// This test pins the open/migration contention branch (the lease acquire
	// runs later, after admission); the engine-lease branch is covered by the
	// reconcileContention classifier test.
	tx.Rollback()
}
