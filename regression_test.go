package arena

import (
	"testing"
	"time"
	"unsafe"
)

func TestHotFieldLayout(t *testing.T) {
	var a Arena
	off := unsafe.Offsetof(a.off)
	if off+unsafe.Sizeof(a.off) > 64 {
		t.Fatalf("off at %d is outside the first cache line with base, limit and seen", off)
	}
	near := map[string]uintptr{
		"base":    unsafe.Offsetof(a.base),
		"limit":   unsafe.Offsetof(a.limit),
		"seen[3]": unsafe.Offsetof(a.seen) + 3*unsafe.Sizeof(a.seen[0]),
	}
	for name, f := range near {
		if d := max(off, f) - min(off, f); d <= 8 {
			t.Fatalf("off is %d bytes from %s: arm64 pairs the loads and stalls on the store", d, name)
		}
	}
}

func TestEmptyInputsStillCheckType(t *testing.T) {
	a := New(Options{})
	defer a.Free()
	mustPanic(t, "Clone nil", func() { Clone[string](a, nil) })
	mustPanic(t, "Append nothing", func() { Append[*int](a, nil) })
}

func TestStringFromBytes(t *testing.T) {
	forEach(t, func(t *testing.T, a *Arena) {
		b := []byte("payload")
		s := a.StringFromBytes(b)
		b[0] = 'X'
		if s != "payload" {
			t.Fatalf("got %q", s)
		}
		if a.StringFromBytes(nil) != "" {
			t.Fatal("empty input")
		}
	})
}

func TestResetTrimsRetainedChunks(t *testing.T) {
	for _, tc := range []struct{ retain, want int }{{0, retainChunks}, {64, 40}, {4, 4}} {
		a := New(Options{ChunkSize: 4096, RetainChunks: tc.retain})
		for range 40 * 4 {
			MakeSlice[byte](a, 1000, 1000)
		}
		if got := a.Stats().Chunks; got < 40 {
			t.Fatalf("setup: %d chunks", got)
		}
		a.Reset()
		if got := a.Stats().Chunks; got != tc.want {
			t.Fatalf("RetainChunks %d: %d chunks kept, want %d", tc.retain, got, tc.want)
		}
		a.Free()
	}
}

func TestTinyChunkSizeIsClamped(t *testing.T) {
	a := New(Options{ChunkSize: 16})
	defer a.Free()
	for range 100 {
		Alloc[int64](a)
	}
	if st := a.Stats(); st.Large != 0 || st.Chunks != 1 {
		t.Fatalf("small allocations went to large chunks: %+v", st)
	}
}

func TestReleaseRecyclesLarge(t *testing.T) {
	a := New(Options{})
	defer a.Free()
	m := a.Mark()
	first := &MakeSlice[uint64](a, 10000, 10000)[0]
	*first = 7
	a.Release(m)
	again := MakeSlice[uint64](a, 10000, 10000)
	if &again[0] != first {
		t.Fatal("large chunk dropped by Release was not reused")
	}
	if again[0] != 0 {
		t.Fatal("reused large chunk is not zeroed")
	}
}

func TestManyTypesStayChecked(t *testing.T) {
	a := New(Options{})
	defer a.Free()
	for range 3 {
		Alloc[int8](a)
		Alloc[int16](a)
		Alloc[int32](a)
		Alloc[int64](a)
		Alloc[float32](a)
		Alloc[float64](a)
	}
	mustPanic(t, "pointer type after many types", func() { Alloc[*int](a) })
	mustPanic(t, "pointer type again", func() { Alloc[*int](a) })
}

func TestPoolGetWaitsForBusyShard(t *testing.T) {
	p := NewPool(Options{}, 1)
	defer p.Close()
	a := p.Get()
	p.Put(a)
	sh := &p.shards[0]
	sh.mu.Lock()
	go func() {
		time.Sleep(20 * time.Millisecond)
		sh.mu.Unlock()
	}()
	if b := p.Get(); b != a {
		t.Fatal("Get created a new arena instead of waiting for the busy shard")
	}
}
