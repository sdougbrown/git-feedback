package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/sdougbrown/git-feedback/internal/forge"
)

// FeedState returns the feed command's persisted cursor for one stream,
// and whether a state row exists. The cursor is the same opaque watch
// cursor baseline returns; a missing row means the feed has never run for
// this stream.
func (s *Store) FeedState(ctx context.Context, targetID, account string) (string, bool, error) {
	streamID, err := s.resolveStream(ctx, targetID, forge.CanonicalAccount(account))
	if err != nil {
		return "", false, err
	}
	var cursor string
	err = s.db.QueryRowContext(ctx,
		`SELECT cursor FROM feed_states WHERE stream_id = ?`, streamID).Scan(&cursor)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, &Error{Code: CodeStore, Message: fmt.Sprintf("read feed state: %v", err)}
	}
	return cursor, true, nil
}

// PutFeedState stores the feed command's cursor for one stream, upserting
// the stream's single row. The stream must exist.
func (s *Store) PutFeedState(ctx context.Context, targetID, account, cursor string) error {
	streamID, err := s.resolveStream(ctx, targetID, forge.CanonicalAccount(account))
	if err != nil {
		return err
	}
	if cursor == "" {
		return &Error{Code: CodeInvalidInput, Message: "feed state cursor is empty"}
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO feed_states (stream_id, cursor, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT (stream_id) DO UPDATE SET cursor = excluded.cursor, updated_at = excluded.updated_at`,
		streamID, cursor, s.Clock.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return &Error{Code: CodeStore, Message: fmt.Sprintf("write feed state: %v", err)}
	}
	return nil
}
