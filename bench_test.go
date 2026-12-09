package arena

import (
	"testing"
)

type benchNode struct {
	ID    int64
	Left  int32
	Right int32
	Val   [4]float64
}

var nodeSink *benchNode

var sliceSink []int64

const perBatch = 10000

func BenchmarkGoNew(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i += perBatch {
		for j := range perBatch {
			n := &benchNode{ID: int64(j)}
			nodeSink = n
		}
	}
}

func BenchmarkArenaAlloc(b *testing.B) {
	for name, opts := range map[string]Options{"default": {}} {
		b.Run(name, func(b *testing.B) {
			a := New(opts)
			defer a.Free()
			b.ReportAllocs()
			for i := 0; i < b.N; i += perBatch {
				for j := range perBatch {
					n := Alloc[benchNode](a)
					n.ID = int64(j)
					nodeSink = n
				}
				a.Reset()
			}
		})
	}
}

func BenchmarkArenaAllocMixedTypes(b *testing.B) {
	a := New(Options{})
	b.ReportAllocs()
	for i := 0; i < b.N; i += perBatch {
		for j := range perBatch {
			n := Alloc[benchNode](a)
			n.ID = int64(*Alloc[int64](a)) + int64(j)
		}
		a.Reset()
	}
}

func BenchmarkAppend(b *testing.B) {
	b.Run("go", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i += 1000 {
			var s []int64
			for j := range 1000 {
				s = append(s, int64(j))
			}
			sliceSink = s
		}
	})
	b.Run("arena", func(b *testing.B) {
		a := New(Options{})
		b.ReportAllocs()
		for i := 0; i < b.N; i += 1000 {
			var s []int64
			for j := range 1000 {
				s = Append(a, s, int64(j))
			}
			sliceSink = s
			a.Reset()
		}
	})
	b.Run("slab", func(b *testing.B) {
		s := NewSlab[int64](2048)
		b.ReportAllocs()
		for i := 0; i < b.N; i += 1000 {
			var xs []int64
			for j := range 1000 {
				xs = s.Append(xs, int64(j))
			}
			sliceSink = xs
			s.Reset()
		}
	})
}

func BenchmarkSlabAlloc(b *testing.B) {
	s := NewSlab[ptrNode](1024)
	defer s.Free()
	b.ReportAllocs()
	for i := 0; i < b.N; i += perBatch {
		for range perBatch {
			n := s.Alloc()
			n.Name = "node"
		}
		s.Reset()
	}
}

func BenchmarkArenaAllocSixTypes(b *testing.B) {
	a := New(Options{})
	b.ReportAllocs()
	for i := 0; i < b.N; i += perBatch {
		for range perBatch / 6 {
			Alloc[int8](a)
			Alloc[int16](a)
			Alloc[int32](a)
			Alloc[int64](a)
			Alloc[float32](a)
			Alloc[float64](a)
		}
		a.Reset()
	}
}
