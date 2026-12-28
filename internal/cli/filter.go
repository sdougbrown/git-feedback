package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"github.com/sdougbrown/git-feedback/internal/forge"
	"github.com/sdougbrown/git-feedback/internal/store"
)

func streamFilter(_ context.Context, inv Invocation, stdout, _ io.Writer) (any, error) {
	author := forge.CanonicalAccount(inv.Flags["author"])
	prefixes := inv.Repeated["body-prefix"]
	suffixes := inv.Repeated["body-suffix"]
	patterns := inv.Repeated["body-regex"]
	if strings.TrimSpace(author) == "" || len(prefixes)+len(suffixes)+len(patterns) == 0 ||
		slices.Contains(prefixes, "") || slices.Contains(suffixes, "") || slices.Contains(patterns, "") {
		return Result{}, &usageError{Message: "filter requires a nonempty --author and at least one nonempty --body-prefix, --body-suffix, or --body-regex"}
	}
	var regexes []*regexp.Regexp
	for _, pattern := range patterns {
		re, err := regexp.Compile(pattern)
		if err != nil {
			return Result{}, &usageError{Message: fmt.Sprintf("invalid --body-regex %q: %v", pattern, err)}
		}
		regexes = append(regexes, re)
	}
	matchesBody := func(body string) bool {
		return slices.ContainsFunc(prefixes, func(prefix string) bool { return strings.HasPrefix(body, prefix) }) ||
			slices.ContainsFunc(suffixes, func(suffix string) bool { return strings.HasSuffix(body, suffix) }) ||
			slices.ContainsFunc(regexes, func(re *regexp.Regexp) bool { return re.MatchString(body) })
	}
	const maxRecord = 1 << 20
	record, err := io.ReadAll(io.LimitReader(stdin, maxRecord+1))
	if err != nil {
		return Result{}, err
	}
	if len(record) <= maxRecord && matchesFeedRecord(record, author, matchesBody) {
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

type filterComment struct {
	Author string  `json:"author"`
	Body   *string `json:"body"`
}

func matchesFeedRecord(record []byte, author string, matchesBody func(string) bool) bool {
	var message struct {
		Data struct {
			HasMore   *bool `json:"has_more"`
			Truncated *bool `json:"truncated"`
			Events    []struct {
				Kind       string `json:"kind"`
				ObjectKind string `json:"object_kind"`
				filterComment
				ResolutionState string          `json:"resolution_state"`
				RepliesOnly     bool            `json:"replies_only"`
				Comments        []filterComment `json:"comments"`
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
	matches := func(c filterComment) bool {
		return forge.CanonicalAccount(c.Author) == author && c.Body != nil && matchesBody(*c.Body)
	}
	for _, event := range d.Events {
		switch forge.Kind(event.ObjectKind) {
		case forge.KindComment:
			if (event.Kind != store.KindInitialObservation && event.Kind != store.KindRevision) || !matches(event.filterComment) {
				return false
			}
		case forge.KindThread:
			if event.Kind != store.KindRevision || !event.RepliesOnly || event.ResolutionState != "unresolved" || event.Body != nil || len(event.Comments) == 0 {
				return false
			}
			for _, reply := range event.Comments {
				if !matches(reply) {
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}
