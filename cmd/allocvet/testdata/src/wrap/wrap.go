package wrap

import "github.com/getjump/arena"

func New[T any](a *arena.Arena) *T { return arena.Alloc[T](a) }

type pair[T any] struct{ A, B T }

func Pair[K any, V any](a *arena.Arena) {
	arena.MakeSlice[pair[V]](a, 1, 1)
}

func Indirect[T any](a *arena.Arena) { New[T](a) }

type Store[T any] struct{ items []T }

func (s *Store[T]) Add(a *arena.Arena, v T) { s.items = arena.Append(a, s.items, v) }

func UseSlab[T any]() *arena.Slab[T] { return arena.NewSlab[T](16) }
