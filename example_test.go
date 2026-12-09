package arena_test

import (
	"fmt"

	"github.com/getjump/arena"
)

type point struct{ X, Y int32 }

func Example() {
	a := arena.New(arena.Options{})
	defer a.Free()
	ps := arena.MakeSlice[point](a, 0, 4)
	ps = arena.Append(a, ps, point{1, 2}, point{3, 4})
	m := a.Mark()
	_ = arena.MakeSlice[byte](a, 1024, 1024)
	a.Release(m)
	fmt.Println(ps, a.String("hello"))
	// Output: [{1 2} {3 4}] hello
}

func ExamplePool() {
	p := arena.NewPool(arena.Options{ChunkSize: 1 << 20}, 4)
	defer p.Close()
	a := p.Get()
	n := arena.Alloc[int64](a)
	*n = 42
	fmt.Println(*n)
	p.Put(a)
	// Output: 42
}

type record struct {
	ID   int64
	Name string
	Tags []int32
}

func Example_records() {
	p := arena.NewPool(arena.Options{}, 4)
	defer p.Close()
	a := p.Get()
	defer p.Put(a)

	var recs []record
	for i, name := range []string{"ann", "bob"} {
		recs = append(recs, record{
			ID:   int64(i),
			Name: a.String(name),
			Tags: arena.Clone(a, []int32{int32(i), 7}),
		})
	}
	fmt.Println(recs)
	// Output: [{0 ann [0 7]} {1 bob [1 7]}]
}

func ExampleSlab() {
	type node struct {
		Name string
		Next *node
	}
	var s arena.Slab[node]
	defer s.Free()

	a := s.Alloc()
	a.Name = "head"
	b := s.Alloc()
	b.Name = "tail"
	a.Next = b
	fmt.Println(a.Name, a.Next.Name)
	s.Reset()
	// Output: head tail
}
