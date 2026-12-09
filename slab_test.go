package arena

import (
	"fmt"
	"runtime"
	"sync/atomic"
	"testing"
)

type ptrNode struct {
	Name  string
	Left  *ptrNode
	Right *ptrNode
	Tags  []string
}

func TestSlabAllocAndGC(t *testing.T) {
	var s Slab[ptrNode]
	defer s.Free()

	var nodes []*ptrNode
	for i := range 200 {
		n := s.Alloc()
		if n.Name != "" || n.Left != nil || n.Right != nil || n.Tags != nil {
			t.Fatalf("node %d not zeroed: %+v", i, *n)
		}
		n.Name = fmt.Sprintf("node-%d", i)
		if i > 0 {
			n.Left = nodes[i-1]
		}
		n.Tags = []string{n.Name}
		nodes = append(nodes, n)
	}
	runtime.GC()
	runtime.GC()
	for i, n := range nodes {
		want := fmt.Sprintf("node-%d", i)
		if n.Name != want || len(n.Tags) != 1 || n.Tags[0] != want {
			t.Fatalf("node %d corrupted after GC: %+v", i, *n)
		}
		if i > 0 && n.Left != nodes[i-1] {
			t.Fatalf("node %d link corrupted after GC", i)
		}
	}
	if st := s.Stats(); st.Used == 0 || st.Chunks < 4 {
		t.Fatalf("unexpected stats: %+v", st)
	}

	s.Reset()
	if st := s.Stats(); st.Used != 0 || st.Large != 0 {
		t.Fatalf("after Reset: %+v", st)
	}
	for i := range 200 {
		n := s.Alloc()
		if n.Name != "" || n.Left != nil || n.Right != nil || n.Tags != nil {
			t.Fatalf("reused node %d not zeroed: %+v", i, *n)
		}
		n.Name = "again"
	}
}

func TestSlabResetReleasesPointers(t *testing.T) {
	var s Slab[*[64]byte]
	defer s.Free()

	var collected atomic.Bool
	func() {
		p := new([64]byte)
		runtime.SetFinalizer(p, func(*[64]byte) { collected.Store(true) })
		slot := s.Alloc()
		*slot = p
		s.Reset()
	}()

	for range 10 {
		runtime.GC()
		if collected.Load() {
			return
		}
	}
	t.Fatal("pointer retained after Slab.Reset")
}

func TestSlabSlicesAndLarge(t *testing.T) {
	s := NewSlab[string](8)
	defer s.Free()

	var xs []string
	for i := range 50 {
		xs = s.Append(xs, fmt.Sprintf("v%d", i))
	}
	for i, v := range xs {
		if v != fmt.Sprintf("v%d", i) {
			t.Fatalf("xs[%d] = %q", i, v)
		}
	}
	if s.Stats().Large == 0 {
		t.Fatal("expected large slice when growing past chunk size")
	}

	cl := s.Clone(xs[:5])
	if len(cl) != 5 || cl[4] != "v4" {
		t.Fatalf("clone = %v", cl)
	}
	if s.Clone(nil) != nil {
		t.Fatal("clone of nil must be nil")
	}
	if empty := s.Clone([]string{}); empty == nil || len(empty) != 0 {
		t.Fatal("clone of empty slice must be non-nil empty")
	}

	g := s.Grow([]string{"a"}, 4)
	if len(g) != 1 || cap(g) < 5 || g[0] != "a" {
		t.Fatalf("grow = %v (cap %d)", g, cap(g))
	}

	mustPanic(t, "Slab.MakeSlice bad len", func() { s.MakeSlice(-1, 2) })
	mustPanic(t, "Slab.MakeSlice len > cap", func() { s.MakeSlice(3, 2) })
	mustPanic(t, "Slab.Grow negative", func() { s.Grow(nil, -1) })

	s.Reset()
	if st := s.Stats(); st.Used != 0 || st.Large != 0 {
		t.Fatalf("after Reset: %+v", st)
	}
}

func TestSlabResetTrimsChunks(t *testing.T) {
	s := NewSlab[int](8)
	defer s.Free()
	for range 40 * 8 {
		_ = s.Alloc()
	}
	if got := s.Stats().Chunks; got < 40 {
		t.Fatalf("setup: %d chunks", got)
	}
	s.Reset()
	if got := s.Stats().Chunks; got != retainChunks {
		t.Fatalf("kept %d chunks, want %d", got, retainChunks)
	}
	s.Free()
	if st := s.Stats(); st.Chunks != 0 || st.Reserved != 0 || st.Used != 0 {
		t.Fatalf("after Free: %+v", st)
	}
	p := s.Alloc()
	*p = 99
	if *p != 99 {
		t.Fatal("slab unusable after Free")
	}
}

func TestSlabZeroSize(t *testing.T) {
	var s Slab[struct{}]
	defer s.Free()
	if p := s.Alloc(); p == nil {
		t.Fatal("nil zero-size alloc")
	}
	sl := s.MakeSlice(5, 10)
	if len(sl) != 5 || cap(sl) != 10 {
		t.Fatalf("len=%d cap=%d", len(sl), cap(sl))
	}
	sl = s.Append(sl, struct{}{}, struct{}{})
	if len(sl) != 7 {
		t.Fatalf("len=%d", len(sl))
	}
	s.Reset()
}

func FuzzSlabModel(f *testing.F) {
	f.Add([]byte{0, 1, 2, 3, 4, 5, 6, 7})
	f.Add([]byte{0, 20, 1, 15, 2, 10, 3, 5, 4, 0, 5, 12})
	f.Fuzz(func(t *testing.T, ops []byte) {
		s := NewSlab[string](8)
		defer s.Free()

		var got [4][]string
		var want [4][]string
		next := func() byte {
			if len(ops) == 0 {
				return 0
			}
			b := ops[0]
			ops = ops[1:]
			return b
		}
		verify := func(step int) {
			for i := range got {
				if len(got[i]) != len(want[i]) {
					t.Fatalf("step %d slot %d: len %d, want %d", step, i, len(got[i]), len(want[i]))
				}
				for j := range got[i] {
					if got[i][j] != want[i][j] {
						t.Fatalf("step %d slot %d[%d]: %q, want %q", step, i, j, got[i][j], want[i][j])
					}
				}
			}
		}
		for step := 0; len(ops) > 0; step++ {
			op, arg := next()%7, int(next())
			idx := arg % len(got)
			switch op {
			case 0:
				n := arg % 12
				vs := make([]string, n)
				for j := range vs {
					vs[j] = fmt.Sprintf("%d:%d", step, j)
				}
				got[idx] = s.Append(got[idx], vs...)
				want[idx] = append(want[idx], vs...)
			case 1:
				n := arg % 20
				sl := s.MakeSlice(n, n+arg%5)
				for _, v := range sl[:cap(sl)] {
					if v != "" {
						t.Fatalf("step %d: MakeSlice returned dirty element %q", step, v)
					}
				}
				for j := range sl {
					sl[j] = "x"
				}
			case 2:
				got[idx] = s.Clone(want[idx])
			case 3:
				got[idx] = s.Grow(got[idx], arg%25)
			case 4:
				p := s.Alloc()
				if *p != "" {
					t.Fatalf("step %d: Alloc returned dirty element %q", step, *p)
				}
				*p = "used"
			case 5:
				k := arg % (len(want[idx]) + 1)
				got[idx] = got[idx][:k:k]
				want[idx] = want[idx][:k:k]
			case 6:
				s.Reset()
				got = [4][]string{}
				want = [4][]string{}
			}
			verify(step)
		}
	})
}
