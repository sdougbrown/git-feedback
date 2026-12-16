package cli

import (
	"context"
	"encoding/json"
	"io"
	"slices"
	"strings"

	"github.com/sdougbrown/git-feedback/internal/forge"
	"github.com/sdougbrown/git-feedback/internal/store"
)

func streamFilter(_ context.Context, inv Invocation, stdout, _ io.Writer) (any, error) {
	author := forge.CanonicalAccount(inv.Flags["author"])
	prefixes := inv.Repeated["body-prefix"]
	if strings.TrimSpace(author) == "" || len(prefixes) == 0 || slices.Contains(prefixes, "") {
		return Result{}, &usageError{Message: "filter requires a nonempty --author and one or more nonempty --body-prefix values"}
	}
	const maxRecord = 1 << 20
	record, err := io.ReadAll(io.LimitReader(stdin, maxRecord+1))
	if err != nil {
		return Result{}, err
	}
	if len(record) <= maxRecord && matchesFeedRecord(record, author, prefixes) {
		return Result{}, nil
	}
	if _, err := stdout.Write(record); err != nil {
		return Result{}, err
	}
	if len(record) > maxRecord {
		_, err = io.Copy(stdout, stdin)
	}
	return Result{}, err
}

func matchesFeedRecord(record []byte, author string, prefixes []string) bool {
	var message struct {
		Data struct {
			HasMore   *bool `json:"has_more"`
			Truncated *bool `json:"truncated"`
			Events    []struct {
				Kind       string `json:"kind"`
				ObjectKind string `json:"object_kind"`
				Author     string `json:"author"`
				Body       string `json:"body"`
			} `json:"events"`
		} `json:"data"`
	}
	if json.Unmarshal(record, &message) != nil {
		return false
	}
	d := message.Data
	if d.HasMore == nil || *d.HasMore || d.Truncated == nil || *d.Truncated || len(d.Events) == 0 {
		return false
	}
	for _, event := range d.Events {
		if event.ObjectKind != string(forge.KindComment) || (event.Kind != store.KindInitialObservation && event.Kind != store.KindRevision) ||
			forge.CanonicalAccount(event.Author) != author ||
			!slices.ContainsFunc(prefixes, func(prefix string) bool { return strings.HasPrefix(event.Body, prefix) }) {
			return false
		}
	}
	return true
}
