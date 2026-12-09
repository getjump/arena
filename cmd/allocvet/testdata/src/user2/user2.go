package user2

import (
	"wrap"

	"github.com/getjump/arena"
)

type flat struct{ X int64 }

func use(a *arena.Arena) {
	wrap.New[flat](a)
	wrap.New[*int](a) // want `wrap.New with \*int: contains a pointer \(its type parameter reaches`
	wrap.Pair[*int, flat](a)
	wrap.Pair[flat, string](a)    // want `wrap.Pair with string: contains a string`
	wrap.Indirect[map[int]int](a) // want `wrap.Indirect with map\[int\]int: contains a map`
	var s wrap.Store[[]byte]      // want `wrap.Store with \[\]byte: contains a slice`
	_ = s
	_ = wrap.UseSlab[*int]()
	_ = wrap.UseSlab[string]()
}

func constrained[T *int | *string](a *arena.Arena) { // want constrained:"needsPointerFree"
	arena.Alloc[T](a) // want `arena.Alloc with T: every type allowed by its constraint contains a pointer`
}

func mixed[T *int | int64](a *arena.Arena) { // want mixed:"needsPointerFree"
	arena.Alloc[T](a)
}
