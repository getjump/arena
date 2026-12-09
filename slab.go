package arena

import "unsafe"

// DefaultSlabChunk is the number of elements per Slab chunk when chunkSize is
// zero.
const DefaultSlabChunk = 64

// Slab is a typed region allocator for values of any type T, including types
// that contain Go pointers. Its chunks are ordinary Go slices, so the garbage
// collector scans live elements normally and Reset clears them for reuse.
// The zero value is ready to use. A Slab is not safe for concurrent use.
type Slab[T any] struct {
	_         noCopy
	chunks    [][]T
	large     [][]T
	cur       int
	chunkSize int
}

// NewSlab returns an empty Slab whose regular chunks hold chunkSize elements
// (DefaultSlabChunk if chunkSize <= 0). It allocates no memory until first use.
func NewSlab[T any](chunkSize int) *Slab[T] {
	return &Slab[T]{chunkSize: chunkSize}
}

func (s *Slab[T]) chunkCap() int {
	if s.chunkSize > 0 {
		return s.chunkSize
	}
	return DefaultSlabChunk
}

// Alloc returns a pointer to a new zero T in s.
func (s *Slab[T]) Alloc() *T {
	if s.cur < len(s.chunks) {
		c := &s.chunks[s.cur]
		if n := len(*c); n < cap(*c) {
			*c = (*c)[:n+1]
			return &(*c)[n]
		}
	}
	return s.allocSlow()
}

func (s *Slab[T]) allocSlow() *T {
	if s.cur < len(s.chunks) {
		s.cur++
	}
	if s.cur == len(s.chunks) {
		s.chunks = append(s.chunks, make([]T, 0, s.chunkCap()))
	}
	c := &s.chunks[s.cur]
	*c = (*c)[:1]
	return &(*c)[0]
}

// MakeSlice returns a zeroed slice of T backed by s, like make([]T, length,
// capacity).
func (s *Slab[T]) MakeSlice(length, capacity int) []T {
	if length < 0 || capacity < length {
		panic("arena: Slab.MakeSlice: len out of range")
	}
	if capacity == 0 {
		return make([]T, 0)
	}
	cs := s.chunkCap()
	if capacity > cs {
		buf := make([]T, capacity)
		s.large = append(s.large, buf)
		return buf[:length]
	}
	if s.cur == len(s.chunks) {
		s.chunks = append(s.chunks, make([]T, 0, cs))
	} else if cap(s.chunks[s.cur])-len(s.chunks[s.cur]) < capacity {
		s.cur++
		if s.cur == len(s.chunks) {
			s.chunks = append(s.chunks, make([]T, 0, cs))
		}
	}
	c := &s.chunks[s.cur]
	start := len(*c)
	*c = (*c)[:start+capacity]
	return (*c)[start : start+length : start+capacity]
}

// Grow increases dst's capacity, if necessary, to guarantee space for another n
// elements in s. It panics if n is negative.
func (s *Slab[T]) Grow(dst []T, n int) []T {
	if n < 0 {
		panic("arena: Slab.Grow: negative count")
	}
	if n <= cap(dst)-len(dst) {
		return dst
	}
	return s.growSlow(dst, n)
}

func (s *Slab[T]) growSlow(dst []T, n int) []T {
	need := len(dst) + n
	if need < len(dst) {
		panic("arena: Slab.Grow: len overflow")
	}
	out := s.MakeSlice(len(dst), growCap(cap(dst), need))
	copy(out, dst)
	return out
}

// Append appends vs to dst like the built-in append, allocating growth from s.
func (s *Slab[T]) Append(dst []T, vs ...T) []T {
	if len(vs) <= cap(dst)-len(dst) {
		n := len(dst)
		dst = dst[:n+len(vs)]
		copy(dst[n:], vs)
		return dst
	}
	return s.appendSlow(dst, vs)
}

func (s *Slab[T]) appendSlow(dst []T, vs []T) []T {
	dst = s.growSlow(dst, len(vs))
	n := len(dst)
	dst = dst[:n+len(vs)]
	copy(dst[n:], vs)
	return dst
}

// Clone returns a copy of src backed by s; nil stays nil.
func (s *Slab[T]) Clone(src []T) []T {
	if src == nil {
		return nil
	}
	out := s.MakeSlice(len(src), len(src))
	copy(out, src)
	return out
}

// Reset zeroes all used elements (releasing any Go pointers they hold), drops
// large slices and keeps up to 16 regular chunks for reuse.
func (s *Slab[T]) Reset() {
	for _, c := range s.large {
		clear(c)
	}
	clear(s.large)
	s.large = s.large[:0]
	if len(s.chunks) == 0 {
		return
	}
	for i := range min(s.cur+1, len(s.chunks)) {
		clear(s.chunks[i])
		s.chunks[i] = s.chunks[i][:0]
	}
	if len(s.chunks) > retainChunks {
		clear(s.chunks[retainChunks:])
		s.chunks = s.chunks[:retainChunks]
	}
	s.cur = 0
}

// Free releases all chunks held by s. The Slab stays usable and starts empty.
func (s *Slab[T]) Free() {
	for _, c := range s.large {
		clear(c)
	}
	for _, c := range s.chunks {
		clear(c)
	}
	s.chunks = nil
	s.large = nil
	s.cur = 0
}

// Stats returns the current memory usage of s.
func (s *Slab[T]) Stats() Stats {
	var z T
	elem := unsafe.Sizeof(z)
	st := Stats{Chunks: len(s.chunks), Large: len(s.large)}
	for i, c := range s.chunks {
		st.Reserved += uintptr(cap(c)) * elem
		if i <= s.cur {
			st.Used += uintptr(len(c)) * elem
		}
	}
	for _, c := range s.large {
		n := uintptr(cap(c)) * elem
		st.Reserved += n
		st.Used += n
	}
	return st
}
