CREATE TABLE feed_states (
    stream_id  INTEGER PRIMARY KEY REFERENCES targets(stream_id),
    cursor     TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
