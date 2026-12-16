package cli

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// parseManifestTools runs one manifest command and returns the tool names of
// the rendered document, alongside the raw output.
func parseManifestTools(t *testing.T, argv ...string) (map[string]any, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(argv, &stdout, &stderr)
	if code != ExitOK {
		t.Fatalf("%s: exit code = %d, want 0 (stderr: %s)", strings.Join(argv, " "), code, stderr.String())
	}
	if stderr.String() != "" {
		t.Errorf("%s: stderr = %q, want empty", strings.Join(argv, " "), stderr.String())
	}
	var document struct {
		Version int            `json:"version"`
		Tools   map[string]any `json:"tools"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &document); err != nil {
		t.Fatalf("%s: stdout is not one JSON manifest: %v (%q)", strings.Join(argv, " "), err, stdout.String())
	}
	return document.Tools, stdout.String()
}

// TestManifestCLIRegistryFull runs the default rendering: the full set,
// matching the committed example.
func TestManifestCLIRegistryFull(t *testing.T) {
	tools, _ := parseManifestTools(t, "manifest", "cli-registry")
	var want []string
	for name := range buildSchema().Commands {
		switch name {
		case "feed", "filter", "wait", "store", "manifest", "schema", "show":
			continue
		}
		want = append(want, name)
	}
	if len(tools) != len(want) {
		t.Fatalf("full manifest tools = %v, want %v", tools, want)
	}
	for _, name := range want {
		if _, ok := tools[name]; !ok {
			t.Errorf("full manifest is missing tool %q", name)
		}
	}
}

// TestManifestCLIRegistrySets pins the flag-selected subsets end to end.
func TestManifestCLIRegistrySets(t *testing.T) {
	cases := []struct {
		set   string
		tools []string
	}{
		{"ack-wait", []string{"reconcile", "inbox", "ack"}},
		{"cursor-watch", []string{"reconcile", "baseline", "watch"}},
	}
	for _, tc := range cases {
		tools, _ := parseManifestTools(t, "manifest", "cli-registry", "--set", tc.set)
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

// TestManifestCLIRegistryUnknownSet refuses an unknown subset with the usage
// envelope and exit code 2.
func TestManifestCLIRegistryUnknownSet(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Run([]string{"manifest", "cli-registry", "--set", "bogus"}, &stdout, &stderr)
	if code != ExitUsage {
		t.Fatalf("exit code = %d, want %d", code, ExitUsage)
	}
	var envelope struct {
		Command string `json:"command"`
		Status  string `json:"status"`
		Error   *struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &envelope); err != nil {
		t.Fatalf("stdout is not one JSON envelope: %v (%q)", err, stdout.String())
	}
	if envelope.Status != "error" || envelope.Error == nil || envelope.Error.Code != "usage" {
		t.Errorf("envelope = %+v, want a usage error", envelope)
	}
	if !strings.Contains(envelope.Error.Code, "usage") {
		t.Errorf("error code = %q, want usage", envelope.Error.Code)
	}
}

// TestManifestFeed pins the feed rendering through the CLI, including the
// baked default debounce.
func TestManifestFeed(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Run([]string{"manifest", "feed"}, &stdout, &stderr)
	if code != ExitOK {
		t.Fatalf("exit code = %d, want 0 (stderr: %s)", code, stderr.String())
	}
	var document struct {
		Feeds map[string]struct {
			Command []string `json:"command"`
		} `json:"feeds"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &document); err != nil {
		t.Fatalf("stdout is not one JSON manifest: %v (%q)", err, stdout.String())
	}
	feed, ok := document.Feeds["git-feedback"]
	if !ok {
		t.Fatalf("manifest has no git-feedback feed: %v", document.Feeds)
	}
	want := []string{"sh", "-c", `exec "$1" feed "$GIT_FEEDBACK_URL" --include-self --debounce ` + feedDefaultDebounce.String(), "git-feedback", "git-feedback"}
	if !slices.Equal(feed.Command, want) {
		t.Errorf("feed command = %q, want %q", feed.Command, want)
	}
}

// TestManifestInSchema pins the new surface in the machine-readable schema.
func TestManifestInSchema(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Run([]string{"schema"}, &stdout, &stderr)
	if code != ExitOK {
		t.Fatalf("schema: exit code = %d, want 0 (stderr: %s)", code, stderr.String())
	}
	var document struct {
		Commands map[string]struct {
			Subcommands map[string]struct {
				Flags map[string]struct{} `json:"flags"`
			} `json:"subcommands"`
		} `json:"commands"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &document); err != nil {
		t.Fatalf("parse schema: %v", err)
	}
	manifest, ok := document.Commands["manifest"]
	if !ok {
		t.Fatal("schema is missing the manifest command")
	}
	for _, sub := range []string{"cli-registry", "feed"} {
		if _, ok := manifest.Subcommands[sub]; !ok {
			t.Errorf("schema is missing the manifest %s subcommand", sub)
		}
	}
	registry := manifest.Subcommands["cli-registry"]
	if _, ok := registry.Flags["set"]; !ok {
		t.Error("manifest cli-registry: schema is missing the set flag")
	}
	if _, ok := registry.Flags["executable"]; !ok {
		t.Error("manifest cli-registry: schema is missing the executable flag")
	}
}
