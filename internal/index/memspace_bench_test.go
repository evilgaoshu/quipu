package index

import (
	"fmt"
	"math/rand/v2"
	"testing"
)

// BenchmarkSearch measures one brute-force query over n vectors of 768
// dimensions (the design target is 100k memories per instance).
func BenchmarkSearch(b *testing.B) {
	for _, n := range []int{10_000, 100_000} {
		b.Run(fmt.Sprintf("n=%d", n), func(b *testing.B) {
			const dim = 768
			rng := rand.New(rand.NewPCG(1, 2))
			ms := newMemSpace(dim)
			v := make([]float32, dim)
			for i := 0; i < n; i++ {
				for j := range v {
					v[j] = float32(rng.NormFloat64())
				}
				ms.put(fmt.Sprintf("m%d", i), fmt.Sprintf("p%d", i%10), v)
			}
			q := make([]float32, dim)
			for j := range q {
				q[j] = float32(rng.NormFloat64())
			}
			projects := []string{"p0", "p1", "p2", "p3", "p4", "p5", "p6", "p7", "p8", "p9"}
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if hits := ms.search(q, projects, 50); len(hits) != 50 {
					b.Fatal(len(hits))
				}
			}
		})
	}
}
