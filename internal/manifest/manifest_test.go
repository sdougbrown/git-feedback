package manifest

import (
	"encoding/json"
	"os"
	"testing"
)

// exampleRegistryPath and exampleFeedPath are the committed manifests under
// examples/: they are generated from the renderers, and the drift tests keep
// them that way.
const (
	exampleRegistryPath = "../../examples/cli-registry/git-feedback.json"
	exampleFeedPath     = "../../examples/poo/feeds.json"
)

// parseTools renders one registry manifest and returns its tool names keyed
// by tool.
func parseTools(t *testing.T, rendered []byte) map[string]any {
	t.Helper()
	var document struct {
		Version int            `json:"version"`
		Tools   map[string]any `json:"tools"`
	}
	if err := json.Unmarshal(rendered, &document); err != nil {
		t.Fatalf("parse rendered registry manifest: %v", err)
	}
	if document.Version != 1 {
		t.Fatalf("registry manifest version = %d, want 1", document.Version)
	}
	if len(document.Tools) == 0 {
		t.Fatalf("registry manifest has no tools")
	}
	return document.Tools
}

func TestRegistryInputBounds(t *testing.T) {
	tools := parseTools(t, mustRenderRegistry(t, RegistrySpec{Set: SetAckWait}))
	for _, tc := range []struct{ tool, field, bound string }{
		{"inbox", "limit", "minimum"}, {"ack", "event", "minItems"},
	} {
		schema := tools[tc.tool].(map[string]any)["inputSchema"].(map[string]any)
		prop := schema["properties"].(map[string]any)[tc.field].(map[string]any)
		if prop[tc.bound] != float64(1) {
			t.Errorf("%s.%s permits empty input: %v", tc.tool, tc.field, prop)
		}
	}
}

// TestRegistryFullMatchesExample pins the committed cli-registry example to
// the renderer byte for byte: the example is generated output, and any drift
// between the two fails here.
func TestRegistryFullMatchesExample(t *testing.T) {
	want, err := os.ReadFile(exampleRegistryPath)
	if err != nil {
		t.Fatalf("read committed registry example: %v", err)
	}
	got, err := Registry(RegistrySpec{})
	if err != nil {
		t.Fatalf("render full registry manifest: %v", err)
	}
	if string(got) != string(want) {
		t.Fatalf("rendered full registry manifest drifted from %s; regenerate with `make examples`", exampleRegistryPath)
	}
}

// TestRegistrySets pins the subset membership: the ack/wait set serves the
// controller loop, the cursor/watch set the monitor loop, and reconcile is
// the shared collection entry.
func TestRegistrySets(t *testing.T) {
	cases := []struct {
		set   Set
		tools []string
	}{
		{SetFull, []string{"reconcile", "snapshot", "inbox", "baseline", "watch", "ack"}},
		{SetAckWait, []string{"reconcile", "inbox", "ack"}},
		{SetCursorWatch, []string{"reconcile", "baseline", "watch"}},
	}
	for _, tc := range cases {
		tools := parseTools(t, mustRenderRegistry(t, RegistrySpec{Set: tc.set}))
		if len(tools) != len(tc.tools) {
			t.Fatalf("set %q tools = %v, want %v", tc.set, tools, tc.tools)
		}
		for _, name := range tc.tools {
			if _, ok := tools[name]; !ok {
				t.Errorf("set %q is missing tool %q", tc.set, name)
			}
		}
	}
}

// TestRegistryExecutableOverride pins the --executable contract: every
// rendered command names the requested executable.
func TestRegistryExecutableOverride(t *testing.T) {
	tools := parseTools(t, mustRenderRegistry(t, RegistrySpec{Executable: "gf-override", Set: SetAckWait}))
	for name, value := range tools {
		tool, ok := value.(map[string]any)
		if !ok {
			t.Fatalf("tool %s is not an object", name)
		}
		command, ok := tool["command"].([]any)
		if !ok || len(command) == 0 {
			t.Fatalf("tool %s has no command", name)
		}
		if command[0] != "gf-override" {
			t.Errorf("tool %s command[0] = %v, want gf-override", name, command[0])
		}
	}
}

// TestParseSet covers the set vocabulary and the refusal of unknown values.
func TestParseSet(t *testing.T) {
	for value, want := range map[string]Set{
		"":             SetFull,
		"ack-wait":     SetAckWait,
		"cursor-watch": SetCursorWatch,
	} {
		got, err := ParseSet(value)
		if err != nil {
			t.Errorf("ParseSet(%q): %v", value, err)
		} else if got != want {
			t.Errorf("ParseSet(%q) = %q, want %q", value, got, want)
		}
	}
	if _, err := ParseSet("bogus"); err == nil {
		t.Error("ParseSet(bogus): expected an error")
	}
}

// TestFeedMatchesExample pins the committed feed example to the renderer
// byte for byte, like the registry drift test.
func TestFeedMatchesExample(t *testing.T) {
	want, err := os.ReadFile(exampleFeedPath)
	if err != nil {
		t.Fatalf("read committed feed example: %v", err)
	}
	got, err := Feed(FeedSpec{})
	if err != nil {
		t.Fatalf("render feed manifest: %v", err)
	}
	if string(got) != string(want) {
		t.Fatalf("rendered feed manifest drifted from %s; regenerate with `make examples`", exampleFeedPath)
	}
}

// TestFeedOverrides pins the executable and debounce contracts, including
// the refusal of an unparseable debounce.
func TestFeedOverrides(t *testing.T) {
	const executable = `/path with spaces/"gf";$HOME`
	rendered := mustRenderFeed(t, FeedSpec{Executable: executable, Debounce: "5s"})
	var document struct {
		Feeds map[string]struct {
			Command []string `json:"command"`
		} `json:"feeds"`
	}
	if err := json.Unmarshal(rendered, &document); err != nil {
		t.Fatalf("parse rendered feed manifest: %v", err)
	}
	feed, ok := document.Feeds["git-feedback"]
	if !ok || len(feed.Command) != 5 || feed.Command[4] != executable {
		t.Fatalf("feed entry is missing its command: %v", document.Feeds)
	}
	if want := "exec \"$1\" feed \"$GIT_FEEDBACK_URL\" --include-self --debounce 5s"; feed.Command[2] != want {
		t.Errorf("feed command = %q, want %q", feed.Command[2], want)
	}
	mustRenderFeed(t, FeedSpec{Debounce: "0"})
	if _, err := Feed(FeedSpec{Debounce: "-1s"}); err == nil {
		t.Error("accepted negative debounce")
	}
	if _, err := Feed(FeedSpec{Debounce: "soon"}); err == nil {
		t.Error("Feed with unparseable debounce: expected an error")
	}
}

// mustRenderRegistry and mustRenderFeed fail the test on a render error.
func mustRenderRegistry(t *testing.T, spec RegistrySpec) []byte {
	t.Helper()
	rendered, err := Registry(spec)
	if err != nil {
		t.Fatalf("render registry manifest: %v", err)
	}
	return rendered
}

func mustRenderFeed(t *testing.T, spec FeedSpec) []byte {
	t.Helper()
	rendered, err := Feed(spec)
	if err != nil {
		t.Fatalf("render feed manifest: %v", err)
	}
	return rendered
}
