//go:build qdrant

package index_test

import (
	"fmt"
	"os"
	"testing"
	"time"
)

// TestQdrantServer runs the backend suite against a real Qdrant:
//
//	docker run -d --rm --name quipu-qdrant-test -p 127.0.0.1:16333:6333 qdrant/qdrant
//	QUIPU_TEST_QDRANT_URL=http://127.0.0.1:16333 go test -tags qdrant ./internal/index -run Qdrant
//
// QUIPU_TEST_QDRANT_API_KEY is sent as api-key when set. Collections use a
// unique prefix and are deleted afterwards.
func TestQdrantServer(t *testing.T) {
	url := os.Getenv("QUIPU_TEST_QDRANT_URL")
	if url == "" {
		t.Skip("QUIPU_TEST_QDRANT_URL not set")
	}
	runQdrantSuite(t, url, os.Getenv("QUIPU_TEST_QDRANT_API_KEY"), fmt.Sprintf("quipu_test_%d", time.Now().UnixNano()))
}
