package arena

type Arena struct{}

type Slab[T any] struct{}

func NewSlab[T any](int) *Slab[T]           { return nil }
func Alloc[T any](*Arena) *T                { return nil }
func MakeSlice[T any](*Arena, int, int) []T { return nil }
func Grow[T any](*Arena, []T, int) []T      { return nil }
func Append[T any](*Arena, []T, ...T) []T   { return nil }
func Clone[T any](*Arena, []T) []T          { return nil }
