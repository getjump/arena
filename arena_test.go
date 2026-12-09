package arena

import (
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
	"unsafe"
)

type vec3 struct {
	X, Y, Z float64
}

type mixed struct {
	A byte
	B int64
	C [3]uint16
	D bool
}

func backings() map[string]func() *Arena {
	b := map[string]func() *Arena{
		"heap":       func() *Arena { return New(Options{ChunkSize: 4096}) },
		"debug-heap": func() *Arena { return newArena(Options{ChunkSize: 4096, Debug: true}, false) },
	}
	if pageSize > 0 {
		b["debug-mmap"] = func() *Arena { return newArena(Options{ChunkSize: 4096, Debug: true}, true) }
	}
	return b
}

func forEach(t *testing.T, f func(t *testing.T, a *Arena)) {
	for name, mk := range backings() {
		t.Run(name, func(t *testing.T) {
			a := mk()
			defer a.Free()
			f(t, a)
		})
	}
}

func TestAllocAlignmentAndZero(t *testing.T) {
	forEach(t, func(t *testing.T, a *Arena) {
		for i := range 2000 {
			b := Alloc[byte](a)
			*b = 0xFF
			m := Alloc[mixed](a)
			if uintptr(unsafe.Pointer(m))%unsafe.Alignof(*m) != 0 {
				t.Fatalf("misaligned mixed at %p", m)
			}
			if *m != (mixed{}) {
				t.Fatalf("iteration %d: not zeroed: %+v", i, *m)
			}
			m.B = int64(i)
			v := Alloc[vec3](a)
			if uintptr(unsafe.Pointer(v))%8 != 0 {
				t.Fatalf("misaligned vec3")
			}
			*v = vec3{1, 2, 3}
		}
	})
}

func TestValuesSurviveGC(t *testing.T) {
	forEach(t, func(t *testing.T, a *Arena) {
		ps := make([]*vec3, 0, 10000)
		for i := range 10000 {
			v := Alloc[vec3](a)
			*v = vec3{float64(i), float64(i) * 2, float64(i) * 3}
			ps = append(ps, v)
		}
		runtime.GC()
		runtime.GC()
		for i, v := range ps {
			if *v != (vec3{float64(i), float64(i) * 2, float64(i) * 3}) {
				t.Fatalf("value %d corrupted: %+v", i, *v)
			}
		}
	})
}

func TestResetZeroesAndReuses(t *testing.T) {
	forEach(t, func(t *testing.T, a *Arena) {
		for range 3 {
			for i := range 5000 {
				v := Alloc[vec3](a)
				if *v != (vec3{}) {
					t.Fatalf("dirty memory after reset: %+v", *v)
				}
				v.X = float64(i)
			}
			s := MakeSlice[uint64](a, 100, 100)
			for _, x := range s {
				if x != 0 {
					t.Fatal("dirty slice after reset")
				}
			}
			a.Reset()
			if a.Stats().Used != 0 {
				t.Fatalf("used after reset = %d", a.Stats().Used)
			}
		}
	})
}

func TestReuseDoesNotGrow(t *testing.T) {
	a := New(Options{ChunkSize: 4096})
	for range 1000 {
		Alloc[vec3](a)
	}
	chunks := a.Stats().Chunks
	for range 10 {
		a.Reset()
		for range 1000 {
			Alloc[vec3](a)
		}
	}
	if got := a.Stats().Chunks; got != chunks {
		t.Fatalf("chunks grew from %d to %d", chunks, got)
	}
}

func TestLargeAllocations(t *testing.T) {
	forEach(t, func(t *testing.T, a *Arena) {
		big := MakeSlice[uint64](a, 10000, 10000)
		for i := range big {
			big[i] = uint64(i)
		}
		small := Alloc[uint64](a)
		*small = 42
		for i := range big {
			if big[i] != uint64(i) {
				t.Fatal("large allocation clobbered")
			}
		}
		if a.Stats().Large != 1 {
			t.Fatalf("large = %d", a.Stats().Large)
		}
		a.Reset()
		if a.Stats().Large != 0 {
			t.Fatal("large allocation not released on Reset")
		}
	})
}

func TestAppendGrowsInPlace(t *testing.T) {
	forEach(t, func(t *testing.T, a *Arena) {
		var s []int32
		for i := range 300 {
			s = Append(a, s, int32(i))
		}
		for i, v := range s {
			if v != int32(i) {
				t.Fatalf("s[%d] = %d", i, v)
			}
		}
		s = Append(a, s, 1)
		other := Alloc[int32](a)
		*other = -1
		s2 := Append(a, s[:len(s):len(s)], 7)
		if &s2[0] == &s[0] {
			t.Fatal("append after foreign allocation must copy")
		}
		if s2[len(s2)-1] != 7 || *other != -1 {
			t.Fatal("append corrupted neighbour")
		}
	})
}

func TestAppendInPlaceDoesNotCopy(t *testing.T) {
	a := New(Options{ChunkSize: 1 << 20})
	s := MakeSlice[int64](a, 0, 8)
	first := &s[:1][0]
	for i := range 1000 {
		s = Append(a, s, int64(i))
	}
	if &s[0] != first {
		t.Fatal("expected in-place growth for the last allocation")
	}
}

func TestStringAndClone(t *testing.T) {
	forEach(t, func(t *testing.T, a *Arena) {
		src := strings.Repeat("region", 100)
		s := a.String(src)
		if s != src {
			t.Fatal("string mismatch")
		}
		if unsafe.StringData(s) == unsafe.StringData(src) {
			t.Fatal("string not copied")
		}
		c := Clone(a, []uint16{1, 2, 3})
		if len(c) != 3 || c[2] != 3 {
			t.Fatal("clone mismatch")
		}
		if Clone[int](a, nil) != nil {
			t.Fatal("clone of nil must be nil")
		}
	})
}

func TestMarkRelease(t *testing.T) {
	forEach(t, func(t *testing.T, a *Arena) {
		keep := Alloc[uint64](a)
		*keep = 7
		m := a.Mark()
		usedAtMark := a.Stats().Used
		for range 3000 {
			*Alloc[uint64](a) = 0xDEAD
		}
		MakeSlice[byte](a, 100000, 100000)
		a.Release(m)
		if *keep != 7 {
			t.Fatal("allocation before mark was released")
		}
		if got := a.Stats().Used; got != usedAtMark {
			t.Fatalf("used = %d, want %d", got, usedAtMark)
		}
		if a.Stats().Large != 0 {
			t.Fatal("large allocation after mark not released")
		}
		for range 3000 {
			if v := Alloc[uint64](a); *v != 0 {
				t.Fatal("dirty memory after release")
			}
		}
	})
}

func TestReleaseStaleMarkPanics(t *testing.T) {
	a := New(Options{})
	Alloc[int](a)
	m := a.Mark()
	a.Reset()
	mustPanic(t, "stale mark", func() { a.Release(m) })
}

func TestPointerTypesRejected(t *testing.T) {
	a := New(Options{})
	type withPtr struct {
		N int
		P *int
	}
	mustPanic(t, "pointer struct", func() { Alloc[withPtr](a) })
	mustPanic(t, "string", func() { Alloc[string](a) })
	mustPanic(t, "slice", func() { MakeSlice[[]byte](a, 1, 1) })
	mustPanic(t, "interface", func() { Alloc[any](a) })
	Alloc[[0]*int](a)
	Alloc[struct{}](a)
}

func TestZeroSize(t *testing.T) {
	a := New(Options{})
	p := Alloc[struct{}](a)
	q := Alloc[[0]int64](a)
	if p == nil || q == nil {
		t.Fatal("nil zero-size allocation")
	}
	s := MakeSlice[struct{}](a, 10, 10)
	if len(s) != 10 {
		t.Fatal("zero-size slice length")
	}
	if a.Stats().Chunks != 0 {
		t.Fatal("zero-size allocation must not reserve chunks")
	}
}

func TestHeapBackedPointerOutlivesFree(t *testing.T) {
	a := New(Options{})
	v := Alloc[vec3](a)
	*v = vec3{1, 2, 3}
	a.Free()
	runtime.GC()
	runtime.GC()
	if *v != (vec3{1, 2, 3}) {
		t.Fatal("heap-backed chunk must stay alive while referenced")
	}
}

func TestDebugFaultsAfterReset(t *testing.T) {
	if pageSize == 0 {
		t.Skip("no mmap on this platform")
	}
	a := New(Options{Debug: true})
	defer a.Free()
	v := Alloc[vec3](a)
	v.X = 1
	a.Reset()
	if a.Stats().Retired == 0 {
		t.Fatal("expected retired chunks in guard mode")
	}
	old := debug.SetPanicOnFault(true)
	defer debug.SetPanicOnFault(old)
	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("expected fault on use-after-reset")
		}
		if _, ok := r.(interface{ Addr() uintptr }); !ok {
			t.Fatalf("unexpected panic: %v", r)
		}
	}()
	sinkF = v.X
}

var sinkF float64

func TestHeapDebugPoisonsStale(t *testing.T) {
	a := newArena(Options{Debug: true}, false)
	v := Alloc[uint64](a)
	*v = 1
	a.Reset()
	if *v != 0xA5A5A5A5A5A5A5A5 {
		t.Fatalf("expected poison, got %#x", *v)
	}
}

func mustPanic(t *testing.T, name string, f func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Fatalf("%s: expected panic", name)
		}
	}()
	f()
}

func TestLargeChunksReusedAfterReset(t *testing.T) {
	{
		a := New(Options{})
		big := MakeSlice[uint64](a, 10000, 10000)
		for i := range big {
			big[i] = ^uint64(0)
		}
		first := &big[0]
		a.Reset()
		if st := a.Stats(); st.Large != 0 || st.Reserved < 80000 {
			t.Fatalf("after Reset: %+v", st)
		}
		again := MakeSlice[uint64](a, 10000, 10000)
		if &again[0] != first {
			t.Fatalf("large chunk was not reused")
		}
		for _, v := range again {
			if v != 0 {
				t.Fatalf("reused large chunk is not zeroed")
			}
		}
		_ = MakeSlice[byte](a, 9*DefaultChunkSize, 9*DefaultChunkSize)
		a.Reset()
		if st := a.Stats(); st.Reserved >= 9*DefaultChunkSize {
			t.Fatalf("chunk over the spare budget was kept: %+v", st)
		}
		a.Free()
		if st := a.Stats(); st.Reserved != 0 {
			t.Fatalf("after Free: %+v", st)
		}
	}
}

func TestZeroedAfterReuse(t *testing.T) {
	forEach(t, func(t *testing.T, a *Arena) {
		for round := range 3 {
			dirty := MakeSlice[byte](a, 4096, 4096)
			for i := range dirty {
				dirty[i] = 0xAB
			}
			_ = Clone(a, dirty)
			if round == 1 {
				m := a.Mark()
				_ = Clone(a, dirty)
				a.Release(m)
			} else {
				a.Reset()
			}
			x := Alloc[[64]byte](a)
			for _, v := range x {
				if v != 0 {
					t.Fatalf("round %d: Alloc returned dirty memory", round)
				}
			}
			s := MakeSlice[int64](a, 3, 300)
			for _, v := range s[:cap(s)] {
				if v != 0 {
					t.Fatalf("round %d: MakeSlice returned dirty memory", round)
				}
			}
			g := Append(a, MakeSlice[int64](a, 0, 1), 1, 2, 3, 4, 5)
			for _, v := range g[len(g):cap(g)] {
				if v != 0 {
					t.Fatalf("round %d: Append exposed dirty capacity", round)
				}
			}
			a.Reset()
		}
	})
}
