package index

// SetChunkSize overrides the parallel scan chunk size; the returned
// function restores it.
func SetChunkSize(n int) func() {
	old := chunkSize
	chunkSize = n
	return func() { chunkSize = old }
}
