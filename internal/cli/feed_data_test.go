package cli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/sdougbrown/git-feedback/internal/forge"
	"github.com/sdougbrown/git-feedback/internal/store"
)

func TestFeedDataPreservesWakeWhenIncomplete(t *testing.T) {
	dir, st, clk := handlerEnv(t)
	publishHandler(t, st, "alice")
	base, err := st.StreamBaseline(context.Background(), handlerTarget().ID, "alice")
	if err != nil {
		t.Fatal(err)
	}
	inv := Invocation{Flags: map[string]string{"state-dir": dir}}
	for _, event := range []store.Event{
		{ID: "e1", Kind: store.KindRevision, ObjectKind: "comment"},
		{ID: "e2", Kind: store.KindHeadChanged, ObjectKind: string(forge.KindTarget), URL: strings.Repeat("&", feedMessageLimit)},
	} {
		batch := []store.Event{event}
		data := loadFeedData(inv, clk, handlerTarget().ID, base.Cursor, batch, true)
		line, err := feedMessage(handlerTarget(), batch, true, data)
		if err != nil || !data.Truncated || !data.HasMore || !strings.Contains(line, event.ID) || len(line) >= 1<<20 {
			t.Fatalf("expected bounded wake for %s, err=%v bytes=%d", event.ID, err, len(line))
		}
	}
}

func TestFeedDataReviewAndComment(t *testing.T) {
	dir, st, clk := handlerEnv(t)
	ctx := context.Background()
	publishHandler(t, st, "alice")
	id := handlerTarget().ID
	base, err := st.StreamBaseline(ctx, id, "alice")
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.Publish(ctx, store.PublishInput{Target: handlerTarget(), Account: "alice", Snapshot: &forge.Snapshot{
		Head: "headA", CollectedStart: handlerBaseTime, CollectedEnd: handlerBaseTime,
		Reviews:  []forge.Review{{ID: "r1", Author: "rev", Body: "ship", State: "APPROVED"}},
		Threads:  []forge.Thread{{ID: "t1", Author: "rev", Body: "edited root", Path: "main.go"}},
		Comments: []forge.Comment{{ID: "c1", Author: "bot", Body: "done"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	page, err := st.ReadStream(ctx, store.StreamInput{TargetID: id, Account: "alice", Cursor: base.Cursor})
	if err != nil {
		t.Fatal(err)
	}
	data := loadFeedData(Invocation{Flags: map[string]string{"state-dir": dir}}, clk, id, page.Cursor, page.Events, false)
	items := map[string]map[string]any{}
	for _, raw := range data.Events {
		var item map[string]any
		if err := json.Unmarshal(raw, &item); err != nil {
			t.Fatal(err)
		}
		items[item["object_kind"].(string)] = item
	}
	if items["thread"]["body"] != "edited root" {
		t.Fatalf("thread edit missing: %v", items)
	}
	if data.Truncated || items["review"]["state"] != "APPROVED" || items["review"]["body"] != "ship" || items["comment"]["author"] != "bot" || items["comment"]["body"] != "done" {
		t.Fatalf("unexpected feed data: %v", items)
	}
}
