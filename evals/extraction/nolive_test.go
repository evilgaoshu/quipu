//go:build !live

package extraction

import (
	"testing"

	"github.com/evilgaoshu/quipu/internal/provider"
)

// liveEmbedder is only available with -tags live.
func liveEmbedder(testing.TB) (provider.Embedder, bool) { return nil, false }
