package bench

import (
	"math"
	"runtime"
	"runtime/metrics"
	"testing"
	"unsafe"
)

type node struct {
	next *node
	_    [6]int64
}

var ballast []*node

func setBallast(mb int) {
	ballast = nil
	runtime.GC()
	n := mb << 20 / int(unsafe.Sizeof(node{}))
	if n == 0 {
		return
	}
	ballast = make([]*node, n)
	for i := range ballast {
		ballast[i] = &node{}
		if i > 0 {
			ballast[i].next = ballast[i-1]
		}
	}
	runtime.GC()
}

var gcSamples = []metrics.Sample{
	{Name: "/cpu/classes/gc/total:cpu-seconds"},
	{Name: "/gc/cycles/total:gc-cycles"},
	{Name: "/sched/pauses/total/gc:seconds"},
}

type gcSnap struct {
	cpu    float64
	cycles uint64
	pause  uint64
	hist   []uint64
	bounds []float64
}

func snap() gcSnap {
	metrics.Read(gcSamples)
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	s := gcSnap{cpu: gcSamples[0].Value.Float64(), cycles: gcSamples[1].Value.Uint64(), pause: ms.PauseTotalNs}
	if gcSamples[2].Value.Kind() == metrics.KindFloat64Histogram {
		h := gcSamples[2].Value.Float64Histogram()
		s.hist = append([]uint64(nil), h.Counts...)
		s.bounds = h.Buckets
	}
	return s
}

func pausePercentiles(s0, s1 gcSnap) (p99, maxPause float64, n uint64) {
	if len(s1.hist) == 0 || len(s0.hist) != len(s1.hist) {
		return 0, 0, 0
	}
	d := make([]uint64, len(s1.hist))
	for i := range d {
		d[i] = s1.hist[i] - s0.hist[i]
		n += d[i]
	}
	if n == 0 {
		return 0, 0, 0
	}
	upper := func(i int) float64 {
		if b := s1.bounds[i+1]; !math.IsInf(b, 1) {
			return b
		}
		return s1.bounds[i]
	}
	target := (n*99 + 99) / 100
	var acc uint64
	for i, c := range d {
		if c == 0 {
			continue
		}
		acc += c
		if p99 == 0 && acc >= target {
			p99 = upper(i)
		}
		maxPause = upper(i)
	}
	return p99, maxPause, n
}

func measure(b *testing.B, f func()) {
	runtime.GC()
	s0 := snap()
	b.ResetTimer()
	f()
	b.StopTimer()
	s1 := snap()
	n := float64(b.N)
	b.ReportMetric(float64(s1.cycles-s0.cycles)/n*1e6, "gc/Mop")
	b.ReportMetric((s1.cpu-s0.cpu)*1e9/n, "gc-cpu-ns/op")
	b.ReportMetric(float64(s1.pause-s0.pause)/n, "pause-ns/op")
	p99, mx, _ := pausePercentiles(s0, s1)
	b.ReportMetric(p99*1e6, "stw-p99-us")
	b.ReportMetric(mx*1e6, "stw-max-us")
}
