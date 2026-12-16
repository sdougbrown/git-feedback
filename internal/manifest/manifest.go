// Package manifest renders the canonical feed and CLI-registry manifests the
// manifest commands print. The rendered documents are the single source of
// truth for the example integrations under examples/: a committed example
// that drifts from the rendering fails the drift test, so the examples are
// regenerated with `make examples` instead of edited by hand.
package manifest

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"text/template"
	"time"
)

//go:embed templates/*.tmpl
var templates embed.FS

// DefaultExecutable is the executable the rendered commands invoke when the
// caller passes none.
const DefaultExecutable = "git-feedback"

// DefaultDebounce is the quiet period the rendered feed command uses when the
// caller passes none; it matches the feed command's own default.
const DefaultDebounce = "2s"

// Set names the tool subset a rendered CLI-registry manifest exposes. The
// subsets follow the two consumption loops the contract describes: the
// controller reads and acknowledges (ack/wait), the monitor follows a watch
// cursor (cursor/watch). reconcile is in both because both modes collect on
// their own cadence; snapshot stays in the full set only.
type Set string

const (
	// SetFull is the default: every registered tool.
	SetFull Set = ""
	// SetAckWait is the controller loop: reconcile, inbox, ack.
	SetAckWait Set = "ack-wait"
	// SetCursorWatch is the monitor loop: reconcile, baseline, watch.
	SetCursorWatch Set = "cursor-watch"
)

// ParseSet resolves a --set flag value. The empty value is the full set.
func ParseSet(value string) (Set, error) {
	switch Set(value) {
	case SetFull, SetAckWait, SetCursorWatch:
		return Set(value), nil
	default:
		return "", fmt.Errorf("unknown set %q (want %q, %q, or empty for the full set)", value, SetAckWait, SetCursorWatch)
	}
}

// tools returns the ordered tool names the set exposes.
func (s Set) tools() []string {
	switch s {
	case SetAckWait:
		return []string{"reconcile", "inbox", "ack"}
	case SetCursorWatch:
		return []string{"reconcile", "baseline", "watch"}
	default:
		return []string{"reconcile", "snapshot", "inbox", "baseline", "watch", "ack"}
	}
}

// RegistrySpec is everything one CLI-registry manifest renders from.
type RegistrySpec struct {
	// Executable is command[0] of every tool. Empty uses DefaultExecutable.
	Executable string
	// Set selects the tool subset; empty is the full set.
	Set Set
}

// Registry renders the CLI-registry manifest for spec.
func Registry(spec RegistrySpec) ([]byte, error) {
	if spec.Executable == "" {
		spec.Executable = DefaultExecutable
	}
	if _, err := ParseSet(string(spec.Set)); err != nil {
		return nil, err
	}
	t, err := parseTemplates()
	if err != nil {
		return nil, err
	}
	var body bytes.Buffer
	for i, name := range spec.Set.tools() {
		if i > 0 {
			body.WriteString(",\n")
		}
		if err := t.ExecuteTemplate(&body, "tool-"+name, spec.Executable); err != nil {
			return nil, fmt.Errorf("render tool %s: %w", name, err)
		}
	}
	var out bytes.Buffer
	if err := t.ExecuteTemplate(&out, "registry", struct{ Body string }{body.String()}); err != nil {
		return nil, fmt.Errorf("render registry manifest: %w", err)
	}
	return out.Bytes(), nil
}

// FeedSpec is everything one feed manifest renders from.
type FeedSpec struct {
	// Executable is the executable the rendered feed command invokes.
	// Empty uses DefaultExecutable.
	Executable string
	// Debounce is the quiet period baked into the feed command. Empty uses
	// DefaultDebounce; "0" delivers immediately.
	Debounce string
}

// Feed renders the feed manifest for spec.
func Feed(spec FeedSpec) ([]byte, error) {
	if spec.Executable == "" {
		spec.Executable = DefaultExecutable
	}
	if spec.Debounce == "" {
		spec.Debounce = DefaultDebounce
	}
	if d, err := time.ParseDuration(spec.Debounce); err != nil || d < 0 {
		return nil, fmt.Errorf("debounce %q is not a nonnegative duration", spec.Debounce)
	}
	t, err := parseTemplates()
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := t.ExecuteTemplate(&out, "feed", spec); err != nil {
		return nil, fmt.Errorf("render feed manifest: %w", err)
	}
	return out.Bytes(), nil
}

// parseTemplates parses the embedded manifest templates. HTML escaping stays
// off: the documents contain no HTML, and quoted shell fragments must keep
// their quotes.
func parseTemplates() (*template.Template, error) {
	t, err := template.New("manifests").Funcs(template.FuncMap{
		"json": func(value any) (string, error) {
			encoded, err := json.Marshal(value)
			if err != nil {
				return "", err
			}
			return string(encoded), nil
		},
	}).ParseFS(templates, "templates/*.tmpl")
	if err != nil {
		return nil, fmt.Errorf("parse manifest templates: %w", err)
	}
	return t, nil
}
