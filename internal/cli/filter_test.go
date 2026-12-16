package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestFilterDelivery(t *testing.T) {
	const comment = "{\"kind\":\"revision\",\"object_kind\":\"comment\",\"author\":\"Agent\",\"body\":\"👾 AI Agent done\"}"
	wrap := func(events string) string {
		return " {\"text\":\"feedback\",\"data\":{\"has_more\":false,\"truncated\":false,\"events\":[" + events + "]}}\n"
	}
	marked := wrap(comment)
	for _, tc := range []struct {
		name, input string
		drop        bool
	}{
		{"marked", marked, true},
		{"second prefix", wrap(strings.Replace(comment, "👾 AI Agent done", "`👾 AI Agent` done", 1)), true},
		{"initial comment", wrap(strings.Replace(comment, "revision", "initial_observation", 1)), true},
		{"other author", wrap(strings.Replace(comment, `"Agent"`, `"human"`, 1)), false},
		{"mixed", wrap(comment + "," + strings.Replace(comment, "👾 AI Agent done", "Thanks", 1)), false},
		{"thread", wrap(strings.Replace(comment, `"comment"`, `"thread"`, 1)), false},
		{"removal", wrap(strings.Replace(comment, "revision", "not_observed", 1)), false},
		{"truncated", strings.Replace(marked, `"truncated":false`, `"truncated":true`, 1), false},
		{"more", strings.Replace(marked, `"has_more":false`, `"has_more":true`, 1), false},
		{"missing completeness", strings.Replace(marked, `"truncated":false,`, "", 1), false},
		{"empty events", wrap(""), false},
		{"no data", `{"text":"feedback"}`, false},
		{"malformed", "{", false},
		{"oversized", marked + strings.Repeat(" ", 1<<20), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withStdin(t, tc.input)
			var out, stderr bytes.Buffer
			code := Run([]string{"filter", "--author", "agent", "--body-prefix", "👾 AI Agent", "--body-prefix", "`👾 AI Agent`"}, &out, &stderr)
			want := tc.input
			if tc.drop {
				want = ""
			}
			if code != ExitOK || out.String() != want || stderr.Len() != 0 {
				t.Fatalf("exit %d, stdout %d bytes (want %d), stderr %q", code, out.Len(), len(want), stderr.String())
			}
		})
	}
}

func TestFilterRejectsEmptyPrefix(t *testing.T) {
	withStdin(t, `{"text":"feedback"}`)
	var out, stderr bytes.Buffer
	if code := Run([]string{"filter", "--author", "agent", "--body-prefix", ""}, &out, &stderr); code != ExitUsage || out.Len() != 0 {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out.String(), stderr.String())
	}
}
