package index

import (
	"container/heap"
	"runtime"
	"sort"
	"sync"
)

// memSpace holds one space's vectors in a flat slice for cache-friendly
// brute-force scans.
type memSpace struct {
	mu       sync.RWMutex
	dim      int
	ids      []string
	projects []int32   // index into projNames
	vecs     []float32 // len(ids) * dim
	pos      map[string]int
	projIdx  map[string]int32
	projName []string
}

func newMemSpace(dim int) *memSpace {
	return &memSpace{dim: dim, pos: map[string]int{}, projIdx: map[string]int32{}}
}

func (m *memSpace) project(id string) int32 {
	if p, ok := m.projIdx[id]; ok {
		return p
	}
	p := int32(len(m.projName))
	m.projName = append(m.projName, id)
	m.projIdx[id] = p
	return p
}

// put inserts or replaces a vector. Caller holds the write lock.
func (m *memSpace) put(id, project string, v []float32) {
	p := m.project(project)
	if i, ok := m.pos[id]; ok {
		copy(m.vecs[i*m.dim:(i+1)*m.dim], v)
		m.projects[i] = p
		return
	}
	m.pos[id] = len(m.ids)
	m.ids = append(m.ids, id)
	m.projects = append(m.projects, p)
	m.vecs = append(m.vecs, v...)
}

// setProject changes a vector's project. Caller holds the write lock.
func (m *memSpace) setProject(id, project string) {
	if i, ok := m.pos[id]; ok {
		m.projects[i] = m.project(project)
	}
}

// remove deletes a vector by swapping in the last one. Caller holds the
// write lock.
func (m *memSpace) remove(id string) {
	i, ok := m.pos[id]
	if !ok {
		return
	}
	last := len(m.ids) - 1
	if i != last {
		m.ids[i] = m.ids[last]
		m.projects[i] = m.projects[last]
		copy(m.vecs[i*m.dim:(i+1)*m.dim], m.vecs[last*m.dim:(last+1)*m.dim])
		m.pos[m.ids[i]] = i
	}
	m.ids = m.ids[:last]
	m.projects = m.projects[:last]
	m.vecs = m.vecs[:last*m.dim]
	delete(m.pos, id)
}

// chunkSize is the minimum number of vectors scanned per goroutine (a
// variable for tests).
var chunkSize = 4096

func (m *memSpace) search(q []float32, projectIDs []string, k int) []Hit {
	m.mu.RLock()
	defer m.mu.RUnlock()
	n := len(m.ids)
	if n == 0 {
		return nil
	}
	allowed := make([]bool, len(m.projName))
	anyAllowed := false
	for _, id := range projectIDs {
		if p, ok := m.projIdx[id]; ok {
			allowed[p] = true
			anyAllowed = true
		}
	}
	if !anyAllowed {
		return nil
	}
	workers := min(runtime.GOMAXPROCS(0), (n+chunkSize-1)/chunkSize)
	if workers < 1 {
		workers = 1
	}
	per := (n + workers - 1) / workers
	results := make([]topK, workers)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		lo, hi := w*per, min((w+1)*per, n)
		if lo >= hi {
			continue
		}
		wg.Add(1)
		go func(w, lo, hi int) {
			defer wg.Done()
			t := topK{k: k}
			dim := m.dim
			for i := lo; i < hi; i++ {
				if !allowed[m.projects[i]] {
					continue
				}
				t.offer(i, dot(q, m.vecs[i*dim:(i+1)*dim]))
			}
			results[w] = t
		}(w, lo, hi)
	}
	wg.Wait()
	all := topK{k: k}
	for _, r := range results {
		for _, e := range r.h {
			all.offer(e.i, e.s)
		}
	}
	sort.Slice(all.h, func(a, b int) bool {
		if all.h[a].s != all.h[b].s {
			return all.h[a].s > all.h[b].s
		}
		return m.ids[all.h[a].i] < m.ids[all.h[b].i]
	})
	out := make([]Hit, len(all.h))
	for i, e := range all.h {
		out[i] = Hit{MemoryID: m.ids[e.i], Score: e.s}
	}
	return out
}

// dot is the inner product; vectors are unit length, so it is the cosine.
func dot(a, b []float32) float32 {
	var s0, s1, s2, s3 float32
	n := len(a)
	b = b[:n]
	i := 0
	for ; i+4 <= n; i += 4 {
		s0 += a[i] * b[i]
		s1 += a[i+1] * b[i+1]
		s2 += a[i+2] * b[i+2]
		s3 += a[i+3] * b[i+3]
	}
	for ; i < n; i++ {
		s0 += a[i] * b[i]
	}
	return s0 + s1 + s2 + s3
}

type scored struct {
	i int
	s float32
}

// topK keeps the k highest scores in a min-heap.
type topK struct {
	k int
	h minHeap
}

func (t *topK) offer(i int, s float32) {
	if len(t.h) < t.k {
		heap.Push(&t.h, scored{i, s})
		return
	}
	if s > t.h[0].s {
		t.h[0] = scored{i, s}
		heap.Fix(&t.h, 0)
	}
}

type minHeap []scored

func (h minHeap) Len() int           { return len(h) }
func (h minHeap) Less(a, b int) bool { return h[a].s < h[b].s }
func (h minHeap) Swap(a, b int)      { h[a], h[b] = h[b], h[a] }
func (h *minHeap) Push(x any)        { *h = append(*h, x.(scored)) }
func (h *minHeap) Pop() any {
	old := *h
	x := old[len(old)-1]
	*h = old[:len(old)-1]
	return x
}
