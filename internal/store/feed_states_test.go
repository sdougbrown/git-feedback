package store

import (
	"context"
	"testing"

	"github.com/sdougbrown/git-feedback/internal/forge"
)

func TestColdFeedKeepsChangesAfterFirstPublication(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	target := testTarget()
	for _, body := range []string{"original", "changed"} {
		_, err := st.Publish(ctx, PublishInput{Target: target, Account: "alice",
			Snapshot: mkSnapshot("head-1", []forge.Thread{{ID: "t1", Author: "rev", Body: body}}, nil, nil)})
		if err != nil {
			t.Fatal(err)
		}
	}
	cursor, err := st.StartFeed(ctx, target.ID, "alice", true)
	if err != nil {
		t.Fatal(err)
	}
	page, err := st.ReadStream(ctx, StreamInput{TargetID: target.ID, Account: "alice", Cursor: cursor})
	if err != nil || len(page.Events) != 1 || page.Events[0].Kind != KindRevision {
		t.Fatalf("expected only the second publication: %+v, %v", page, err)
	}
}

// TestFeedStateRoundTrip: the feed cursor persists per stream, upserts in
// place, and disappears with the stream on a scoped reset. A store with no
// feed state reports it as absent, and a cursor-less write is rejected.
func TestFeedStateRoundTrip(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	if _, err := st.Publish(ctx, PublishInput{
		Target:  testTarget(),
		Account: "alice",
		Snapshot: mkSnapshot("head-1",
			[]forge.Thread{{ID: "t1", Author: "rev", Body: "fix this", Path: "main.go"}},
			nil, nil),
	}); err != nil {
		t.Fatalf("publish: %v", err)
	}

	if _, ok, err := st.FeedState(ctx, testTarget().ID, "alice"); err != nil || ok {
		t.Fatalf("empty store feed state = (%q, %v), want absent", "", err)
	}
	if err := st.PutFeedState(ctx, testTarget().ID, "alice", ""); err == nil {
		t.Fatal("empty cursor write was accepted")
	}
	if err := st.PutFeedState(ctx, testTarget().ID, "alice", "cur-1"); err != nil {
		t.Fatalf("put feed state: %v", err)
	}
	got, ok, err := st.FeedState(ctx, testTarget().ID, "alice")
	if err != nil || !ok || got != "cur-1" {
		t.Fatalf("feed state = (%q, %v, %v), want cur-1", got, ok, err)
	}
	if err := st.PutFeedState(ctx, testTarget().ID, "alice", "cur-2"); err != nil {
		t.Fatalf("upsert feed state: %v", err)
	}
	if got, _, err := st.FeedState(ctx, testTarget().ID, "alice"); err != nil || got != "cur-2" {
		t.Fatalf("feed state after upsert = %q (%v), want cur-2", got, err)
	}

	if got, err := st.StartFeed(ctx, testTarget().ID, "alice", false); err != nil || got != "cur-2" {
		t.Fatalf("resume = %q (%v), want cur-2", got, err)
	}

	// Another account's stream is unaffected; its state is its own.
	if _, err := st.Publish(ctx, PublishInput{
		Target:  testTarget(),
		Account: "bob",
		Snapshot: mkSnapshot("head-1",
			[]forge.Thread{{ID: "t1", Author: "rev", Body: "fix this", Path: "main.go"}},
			nil, nil),
	}); err != nil {
		t.Fatalf("publish bob: %v", err)
	}
	if err := st.PutFeedState(ctx, testTarget().ID, "bob", "bob-cur"); err != nil {
		t.Fatalf("put bob feed state: %v", err)
	}
	if got, _, _ := st.FeedState(ctx, testTarget().ID, "alice"); got != "cur-2" {
		t.Fatalf("alice state = %q after bob write, want cur-2", got)
	}

	// A scoped reset removes the state with the stream.
	if _, err := st.ResetTarget(ctx, testTarget().ID); err != nil {
		t.Fatalf("reset target: %v", err)
	}
	if _, _, err := st.FeedState(ctx, testTarget().ID, "alice"); err == nil {
		t.Fatal("feed state read succeeded after the stream was reset, want unknown_stream")
	}
}
