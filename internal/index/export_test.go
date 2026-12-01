package index

// SetChunkSize overrides the parallel scan chunk size; the returned
// function restores it.
func SetChunkSize(n int) func() {
	old := chunkSize
	chunkSize = n
	return func() { chunkSize = old }
}

// PointID exposes the memory id -> Qdrant point id mapping.
func PointID(memoryID string) string { return pointID(memoryID) }
