package user

import "github.com/getjump/arena"

type flat struct {
	ID  int64
	Pos [3]float32
}

type withName struct {
	ID   int64
	Name string
}

type nested struct {
	Inner [2]withName
}

type node struct{ Next *node }

type box[T any] struct{ V T }

func use(ar *arena.Arena) {
	arena.Alloc[flat](ar)
	arena.MakeSlice[[4]int](ar, 1, 1)
	arena.Alloc[withName](ar)         // want `arena.Alloc with withName: field Name contains a string`
	arena.MakeSlice[nested](ar, 2, 2) // want `arena.MakeSlice with nested: field Inner field Name contains a string`
	arena.Alloc[node](ar)             // want `arena.Alloc with node: field Next contains a pointer`
	arena.Alloc[box[int]](ar)
	arena.Alloc[box[[]int]](ar) // want `field V contains a slice`
	arena.Alloc[[0]*int](ar)
	_ = arena.Grow[any](ar, nil, 4)  // want `contains an interface`
	_ = arena.Clone[string](ar, nil) // want `contains a string`
	_ = arena.Append[*int](ar, nil)  // want `contains a pointer`

	var s arena.Slab[node]
	_ = s
	_ = arena.NewSlab[withName](8)
}

func generic[T any](a *arena.Arena) { // want generic:"needsPointerFree"
	arena.Alloc[T](a)
}
