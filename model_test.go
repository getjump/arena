package arena

import (
	"bytes"
	"testing"
)

type modelSlot struct {
	got  []int32
	want []int32
	b    []byte
	bw   []byte
	s    string
	sw   string
}

func FuzzModel(f *testing.F) {
	f.Add([]byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9})
	f.Add([]byte{1, 40, 1, 40, 2, 3, 9, 1, 200, 4, 0, 5, 7})
	f.Add(bytes.Repeat([]byte{1, 250, 6, 3}, 20))
	f.Fuzz(func(t *testing.T, ops []byte) {
		for name, mk := range backings() {
			a := mk()
			runModel(t, name, a, ops)
			a.Free()
		}
	})
}

func runModel(t *testing.T, name string, a *Arena, ops []byte) {
	var slots [4]modelSlot
	var marks []Mark
	marked := [][4]modelSlot{}
	next := func() byte {
		if len(ops) == 0 {
			return 0
		}
		b := ops[0]
		ops = ops[1:]
		return b
	}
	verify := func(step int) {
		for i := range slots {
			sl := &slots[i]
			if len(sl.got) != len(sl.want) || !equal32(sl.got, sl.want) {
				t.Fatalf("%s step %d: slot %d ints %v, want %v", name, step, i, sl.got, sl.want)
			}
			if !bytes.Equal(sl.b, sl.bw) || sl.s != sl.sw {
				t.Fatalf("%s step %d: slot %d bytes or string corrupted", name, step, i)
			}
		}
	}
	for step := 0; len(ops) > 0; step++ {
		op, arg := next()%10, int(next())
		sl := &slots[arg%len(slots)]
		switch op {
		case 0:
			vs := make([]int32, arg%37)
			for j := range vs {
				vs[j] = int32(step*1000 + j)
			}
			sl.got = Append(a, sl.got, vs...)
			sl.want = append(sl.want, vs...)
		case 1:
			n := arg * 23
			src := bytes.Repeat([]byte{byte(step)}, n)
			sl.b, sl.bw = Clone(a, src), src
		case 2:
			s := string(bytes.Repeat([]byte{'a' + byte(step%26)}, arg%50))
			if arg%2 == 0 {
				sl.s, sl.sw = a.String(s), s
			} else {
				sl.s, sl.sw = a.StringFromBytes([]byte(s)), s
			}
		case 3:
			n := arg * 9
			z := MakeSlice[uint64](a, n, n+arg%5)
			for _, v := range z[:cap(z)] {
				if v != 0 {
					t.Fatalf("%s step %d: MakeSlice returned dirty memory", name, step)
				}
			}
			for j := range z {
				z[j] = ^uint64(0)
			}
		case 4:
			k := arg % (len(sl.want) + 1)
			sl.got, sl.want = sl.got[:k:k], sl.want[:k:k]
		case 5:
			marks = append(marks, a.Mark())
			marked = append(marked, slots)
		case 6:
			if len(marks) == 0 {
				continue
			}
			m := marks[len(marks)-1]
			marks, slots = marks[:len(marks)-1], marked[len(marked)-1]
			marked = marked[:len(marked)-1]
			a.Release(m)
		case 7:
			a.Reset()
			slots, marks, marked = [4]modelSlot{}, nil, nil
		case 8:
			v := Alloc[[3]int64](a)
			if *v != ([3]int64{}) {
				t.Fatalf("%s step %d: Alloc returned dirty memory", name, step)
			}
			*v = [3]int64{-1, -1, -1}
		case 9:
			n := arg % 40
			oldCap := cap(sl.got)
			sl.got = Grow(a, sl.got, n)
			if cap(sl.got)-len(sl.got) < n {
				t.Fatalf("%s step %d: Grow cap %d len %d < %d", name, step, cap(sl.got), len(sl.got), n)
			}
			if cap(sl.got) > oldCap {
				for _, v := range sl.got[oldCap:cap(sl.got)] {
					if v != 0 {
						t.Fatalf("%s step %d: Grow exposed dirty capacity", name, step)
					}
				}
			}
		}
		verify(step)
	}
}

func equal32(a, b []int32) bool {
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
