package cli

import (
	"context"
	"encoding/json"
	"time"

	"github.com/sdougbrown/git-feedback/internal/clock"
	"github.com/sdougbrown/git-feedback/internal/forge"
	"github.com/sdougbrown/git-feedback/internal/store"
)

type feedData struct {
	Events    []json.RawMessage `json:"events"`
	HasMore   bool              `json:"has_more"`
	Truncated bool              `json:"truncated"`
}

// A timeout can trigger delivery. Give the final local read its own budget
// so a cancelled wait never suppresses the wake.
func loadFeedData(inv Invocation, clk clock.Clock, targetID, cursor string, batch []store.Event, more bool) *feedData {
	data := &feedData{Events: []json.RawMessage{}, HasMore: more}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	st, err := openHookedStore(inv, clk, time.Second)
	if err != nil {
		data.Truncated = true
		return data
	}
	defer st.Close()
	remaining := feedMessageLimit
	err = st.WalkFeedObjects(ctx, targetID, cursor, batch, func(ev store.Event, obj any) bool {
		item := eventMap(ev)
		switch v := obj.(type) {
		case *forge.Comment:
			item["body"] = v.Body
		case *forge.Review:
			item["body"], item["state"] = v.Body, v.State
		case *store.FeedThread:
			if v.RepliesOnly {
				item["replies_only"] = true
			}
			if v.Body != "" {
				item["body"] = v.Body
			}
			item["comments"], item["path"], item["resolution_state"] = v.Comments, v.Path, v.ResolutionState
		}
		encoded, err := json.Marshal(item)
		if err != nil || len(encoded)+1 > remaining {
			data.Truncated = true
			return false
		}
		remaining -= len(encoded) + 1
		data.Events = append(data.Events, encoded)
		return true
	})
	if err != nil {
		data.Events = []json.RawMessage{}
		data.Truncated = true
	}
	return data
}
