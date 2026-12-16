package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/sdougbrown/git-feedback/internal/manifest"
)

// rawOutput is written verbatim: the manifest commands print rendered
// manifest documents, not result envelopes. A host loads the output straight
// into a registry or feed loader.
type rawOutput []byte

// manifestExecutable resolves the executable the manifest commands bake into
// the rendered entries.
func manifestExecutable(inv Invocation) string {
	if executable := inv.Flags["executable"]; executable != "" {
		return executable
	}
	return manifest.DefaultExecutable
}

// manifestFailure wraps a manifest rendering refusal as a caller error.
func manifestFailure(command string, err error) error {
	return &usageError{Message: fmt.Sprintf("%s: %v", command, err)}
}

// handleManifestCLIRegistry returns the CLI-registry manifest for verbatim
// output. --set selects the tool subset; without it the full set renders.
func handleManifestCLIRegistry(ctx context.Context, inv Invocation, _ io.Writer) (any, error) {
	set, err := manifest.ParseSet(inv.Flags["set"])
	if err != nil {
		return nil, manifestFailure("manifest cli-registry", err)
	}
	rendered, err := manifest.Registry(manifest.RegistrySpec{Executable: manifestExecutable(inv), Set: set})
	if err != nil {
		return nil, manifestFailure("manifest cli-registry", err)
	}
	return rawOutput(rendered), nil
}

// handleManifestFeed returns the feed manifest for verbatim output.
func handleManifestFeed(ctx context.Context, inv Invocation, _ io.Writer) (any, error) {
	rendered, err := manifest.Feed(manifest.FeedSpec{
		Executable: manifestExecutable(inv),
		Debounce:   inv.Flags["debounce"],
	})
	if err != nil {
		return nil, manifestFailure("manifest feed", err)
	}
	return rawOutput(rendered), nil
}
