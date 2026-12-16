package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/sdougbrown/git-feedback/internal/manifest"
)

func handleManifestCLIRegistry(_ context.Context, inv Invocation, stdout, _ io.Writer) (any, error) {
	rendered, err := manifest.Registry(manifest.RegistrySpec{
		Executable: inv.Flags["executable"], Set: manifest.Set(inv.Flags["set"]),
	})
	return writeManifest(stdout, "manifest cli-registry", rendered, err)
}

func handleManifestFeed(_ context.Context, inv Invocation, stdout, _ io.Writer) (any, error) {
	rendered, err := manifest.Feed(manifest.FeedSpec{
		Executable: inv.Flags["executable"],
		Debounce:   inv.Flags["debounce"],
	})
	return writeManifest(stdout, "manifest feed", rendered, err)
}

// cli-contract dispatches nested commands through Stream or Handle, never Raw.
// Stream owns stdout even on failure, so write the usage envelope here.
func writeManifest(stdout io.Writer, command string, rendered []byte, err error) (any, error) {
	if err != nil {
		usage := &usageError{Message: fmt.Sprintf("%s: %v", command, err)}
		if err := writeResult(stdout, errorResult(command, usage)); err != nil {
			return nil, err
		}
		return nil, usage
	}
	_, err = stdout.Write(rendered)
	return Result{}, err
}
