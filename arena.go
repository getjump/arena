package arena

import (
	"fmt"
	"math"
	"reflect"
	"sync"
	"unsafe"
)

// DefaultChunkSize is the chunk size used when Options.ChunkSize is zero.
const DefaultChunkSize = 64 << 10

const (
	poisonByte      = 0xA5
	spareChunks     = 8
	retainChunks    = 16
	minChunkSize    = 1 << 10
	quarantineBytes = 64 << 20
	maxAlloc        = uintptr(math.MaxInt) >> 1
)

var zeroBase [16]byte

// Options configures an Arena. The zero value is ready to use.
type Options struct {
	// ChunkSize is the size of a regular chunk, at least 1 KiB. Allocations
	// larger than a quarter of it get a chunk of their own.
	ChunkSize int
	// RetainChunks is how many regular chunks Reset keeps for reuse; 0 means 16.
	RetainChunks int
	// Debug makes use after Reset fail loudly: on Linux and macOS retired
	// chunks are made inaccessible and a stale access faults, elsewhere freed
	// memory is filled with 0xA5.
	Debug bool
}

// Stats reports the memory an Arena uses (Used) and holds (Reserved), the
// number of regular, large and debug-retired chunks.
type Stats struct {
	Used     uintptr
	Reserved uintptr
	Chunks   int
	Large    int
	Retired  int
}

// Mark is a position in an Arena, taken by Arena.Mark.
type Mark struct {
	epoch uint64
	cur   int
	off   uintptr
	large int
}

type chunk struct {
	base unsafe.Pointer
	size uintptr
	used uintptr
}

type noCopy struct{}

func (*noCopy) Lock()   {}
func (*noCopy) Unlock() {}

// Arena is a region of memory for pointer-free values that are freed
// together. It is not safe for concurrent use. Values from it are valid until
// Reset, Free, or a Release to a mark taken before them.
type Arena struct {
	_     noCopy
	base  unsafe.Pointer
	limit uintptr
	seen  [4]unsafe.Pointer
	_     uintptr
	off   uintptr

	opts       Options
	mapped     bool
	chunkSize  uintptr
	chunks     []chunk
	large      []chunk
	spare      []chunk
	retired    []chunk
	quarantine uintptr
	types      map[unsafe.Pointer]struct{}
	cur        int
	epoch      uint64
}

// New returns an empty Arena. It allocates no memory until first use.
func New(opts Options) *Arena {
	return newArena(opts, opts.Debug && pageSize > 0)
}

func newArena(opts Options, mapped bool) *Arena {
	size := uintptr(DefaultChunkSize)
	if opts.ChunkSize > 0 {
		size = max(uintptr(opts.ChunkSize), minChunkSize)
	}
	if mapped {
		size = roundUp(size, pageSize)
	}
	return &Arena{opts: opts, mapped: mapped, chunkSize: size, cur: -1}
}

// Alloc returns a pointer to a new zero T in a. It panics if T contains
// pointers.
func Alloc[T any](a *Arena) *T {
	var z T
	if unsafe.Sizeof(z) == 0 {
		check[T](a)
		return (*T)(unsafe.Pointer(&zeroBase))
	}
	p := a.allocOf((*T)(nil), unsafe.Sizeof(z), unsafe.Alignof(z))
	clear(unsafe.Slice((*byte)(p), unsafe.Sizeof(z)))
	return (*T)(p)
}

// MakeSlice returns a zeroed slice of T in a, like make([]T, length,
// capacity). It panics if T contains pointers.
func MakeSlice[T any](a *Arena, length, capacity int) []T {
	if length < 0 || capacity < length {
		panic("arena: MakeSlice: len out of range")
	}
	var z T
	size := unsafe.Sizeof(z)
	if size != 0 && uintptr(capacity) > maxAlloc/size {
		panic("arena: MakeSlice: cap out of range")
	}
	n := size * uintptr(capacity)
	if n == 0 {
		check[T](a)
		return unsafe.Slice((*T)(unsafe.Pointer(&zeroBase)), capacity)[:length]
	}
	p := a.allocOf((*T)(nil), n, unsafe.Alignof(z))
	clear(unsafe.Slice((*byte)(p), n))
	return unsafe.Slice((*T)(p), capacity)[:length]
}

// Clone returns a copy of s in a; nil stays nil. It panics if T contains
// pointers.
func Clone[T any](a *Arena, s []T) []T {
	if s == nil {
		check[T](a)
		return nil
	}
	var z T
	n := unsafe.Sizeof(z) * uintptr(len(s))
	if n == 0 {
		check[T](a)
		return unsafe.Slice((*T)(unsafe.Pointer(&zeroBase)), len(s))
	}
	out := unsafe.Slice((*T)(a.allocOf((*T)(nil), n, unsafe.Alignof(z))), len(s))
	copy(out, s)
	return out
}

// Grow increases s's capacity, if necessary, to guarantee space for another n
// elements in a, growing in place when s ends at the top of a. It panics if T
// contains pointers or n is negative.
func Grow[T any](a *Arena, s []T, n int) []T {
	if n < 0 {
		panic("arena: Grow: negative count")
	}
	var e any = (*T)(nil)
	k := (*[2]unsafe.Pointer)(unsafe.Pointer(&e))[0]
	if (k == a.seen[0] || k == a.seen[1] || k == a.seen[2] || k == a.seen[3]) && n <= cap(s)-len(s) {
		return s
	}
	return growSlow(a, s, n)
}

func growSlow[T any](a *Arena, s []T, n int) []T {
	check[T](a)
	if n <= cap(s)-len(s) {
		return s
	}
	need := len(s) + n
	if need < len(s) {
		panic("arena: Grow: len overflow")
	}
	var z T
	size := unsafe.Sizeof(z)
	newCap := growCap(cap(s), need)
	if size != 0 && cap(s) > 0 && a.base != nil && uintptr(newCap) <= maxAlloc/size {
		start := uintptr(unsafe.Pointer(unsafe.SliceData(s)))
		end := start + uintptr(cap(s))*size
		if start >= uintptr(a.base) && end == uintptr(a.base)+a.off {
			extra := uintptr(newCap-cap(s)) * size
			if extra <= a.limit-a.off {
				clear(unsafe.Slice((*byte)(unsafe.Add(a.base, a.off)), extra))
				a.off += extra
				return unsafe.Slice(unsafe.SliceData(s), newCap)[:len(s)]
			}
		}
	}
	out := MakeSlice[T](a, len(s), newCap)
	copy(out, s)
	return out
}

// Append appends vs to s like the built-in append, growing in place when s
// ends at the top of a and otherwise copying into a. It panics if T contains
// pointers.
func Append[T any](a *Arena, s []T, vs ...T) []T {
	var e any = (*T)(nil)
	k := (*[2]unsafe.Pointer)(unsafe.Pointer(&e))[0]
	if (k == a.seen[0] || k == a.seen[1] || k == a.seen[2] || k == a.seen[3]) && len(vs) <= cap(s)-len(s) {
		n := len(s)
		s = s[:n+len(vs)]
		copy(s[n:], vs)
		return s
	}
	return appendSlow(a, s, vs)
}

func appendSlow[T any](a *Arena, s []T, vs []T) []T {
	if len(vs) == 0 {
		check[T](a)
		return s
	}
	s = growSlow(a, s, len(vs))
	n := len(s)
	s = s[:n+len(vs)]
	copy(s[n:], vs)
	return s
}

// String returns a copy of s in a.
func (a *Arena) String(s string) string {
	if len(s) == 0 {
		return ""
	}
	p := a.alloc(uintptr(len(s)), 1)
	copy(unsafe.Slice((*byte)(p), len(s)), s)
	return unsafe.String((*byte)(p), len(s))
}

// StringFromBytes returns a string with a copy of b in a.
func (a *Arena) StringFromBytes(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	p := a.alloc(uintptr(len(b)), 1)
	copy(unsafe.Slice((*byte)(p), len(b)), b)
	return unsafe.String((*byte)(p), len(b))
}

// Mark returns the current position of a for Release.
func (a *Arena) Mark() Mark {
	return Mark{epoch: a.epoch, cur: a.cur, off: a.off, large: len(a.large)}
}

// Release frees everything allocated after m was taken. It panics if m is
// from another arena generation or lies past the current position.
func (a *Arena) Release(m Mark) {
	if m.epoch != a.epoch || m.cur > a.cur || (m.cur == a.cur && m.off > a.off) || m.large > len(a.large) {
		panic("arena: Release: invalid or stale mark")
	}
	a.dropLarge(m.large)
	if a.cur < 0 {
		return
	}
	a.chunks[a.cur].used = a.off
	for i := a.cur; i > m.cur; i-- {
		c := &a.chunks[i]
		a.poison(c.base, c.used)
		c.used = 0
	}
	if m.cur < 0 {
		a.cur, a.base, a.off, a.limit = -1, nil, 0, 0
		return
	}
	c := &a.chunks[m.cur]
	if c.used > m.off {
		a.poison(unsafe.Add(c.base, m.off), c.used-m.off)
	}
	c.used = m.off
	a.cur, a.base, a.off, a.limit = m.cur, c.base, m.off, c.size
}

// Reset frees all values in a and keeps up to RetainChunks chunks for reuse.
// Every pointer, slice and string obtained from a becomes invalid.
func (a *Arena) Reset() {
	a.epoch++
	a.dropLarge(0)
	if a.cur >= 0 {
		a.chunks[a.cur].used = a.off
		if a.mapped {
			for _, c := range a.chunks[:a.cur+1] {
				a.retire(c)
			}
			a.chunks = append(a.chunks[:0], a.chunks[a.cur+1:]...)
		} else {
			for i := range a.chunks[:a.cur+1] {
				c := &a.chunks[i]
				a.poison(c.base, c.used)
				c.used = 0
			}
		}
	}
	keep := retainChunks
	if a.opts.RetainChunks > 0 {
		keep = a.opts.RetainChunks
	}
	if len(a.chunks) > keep {
		for _, c := range a.chunks[keep:] {
			a.release(c)
		}
		clear(a.chunks[keep:])
		a.chunks = a.chunks[:keep]
	}
	a.cur, a.base, a.off, a.limit = -1, nil, 0, 0
}

// Free releases all memory of a. The Arena stays usable and starts empty.
func (a *Arena) Free() {
	for _, cs := range [][]chunk{a.large, a.spare, a.chunks, a.retired} {
		for _, c := range cs {
			a.release(c)
		}
	}
	a.large, a.spare, a.chunks, a.retired, a.quarantine = nil, nil, nil, nil, 0
	a.cur, a.base, a.off, a.limit = -1, nil, 0, 0
	a.epoch++
}

// Stats returns the current memory usage of a.
func (a *Arena) Stats() Stats {
	s := Stats{Chunks: len(a.chunks), Large: len(a.large), Retired: len(a.retired)}
	for i, c := range a.chunks {
		s.Reserved += c.size
		switch {
		case i < a.cur:
			s.Used += c.used
		case i == a.cur:
			s.Used += a.off
		}
	}
	for _, c := range a.large {
		s.Reserved += c.size
		s.Used += c.size
	}
	for _, c := range a.spare {
		s.Reserved += c.size
	}
	return s
}

func check[T any](a *Arena) {
	a.checkType((*T)(nil))
}

func (a *Arena) checkType(e any) {
	key := (*[2]unsafe.Pointer)(unsafe.Pointer(&e))[0]
	if key != a.seen[0] && key != a.seen[1] && key != a.seen[2] && key != a.seen[3] {
		a.admit(e, key)
	}
}

func (a *Arena) allocOf(e any, size, align uintptr) unsafe.Pointer {
	key := (*[2]unsafe.Pointer)(unsafe.Pointer(&e))[0]
	if key != a.seen[0] && key != a.seen[1] && key != a.seen[2] && key != a.seen[3] {
		a.admit(e, key)
	}
	off := a.off + (-(uintptr(a.base) + a.off) & (align - 1))
	if end := off + size; end <= a.limit {
		a.off = end
		return unsafe.Add(a.base, off)
	}
	return a.allocSlow(size, align)
}

func (a *Arena) alloc(size, align uintptr) unsafe.Pointer {
	off := a.off + (-(uintptr(a.base) + a.off) & (align - 1))
	if end := off + size; end <= a.limit {
		a.off = end
		return unsafe.Add(a.base, off)
	}
	return a.allocSlow(size, align)
}

func (a *Arena) admit(e any, key unsafe.Pointer) {
	if _, ok := a.types[key]; ok {
		copy(a.seen[1:], a.seen[:len(a.seen)-1])
		a.seen[0] = key
		return
	}
	if t := reflect.TypeOf(e).Elem(); hasPointers(t) {
		panic(fmt.Sprintf("arena: type %v contains pointers: the GC does not scan arena memory; keep it in ordinary Go memory or store indices instead", t))
	}
	if a.types == nil {
		a.types = make(map[unsafe.Pointer]struct{})
	}
	a.types[key] = struct{}{}
	copy(a.seen[1:], a.seen[:len(a.seen)-1])
	a.seen[0] = key
}

var pointerFree sync.Map

func hasPointers(t reflect.Type) bool {
	if v, ok := pointerFree.Load(t); ok {
		return !v.(bool)
	}
	r := scanType(t)
	pointerFree.Store(t, !r)
	return r
}

func scanType(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Bool,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Float32, reflect.Float64, reflect.Complex64, reflect.Complex128:
		return false
	case reflect.Array:
		return t.Len() > 0 && scanType(t.Elem())
	case reflect.Struct:
		for i := range t.NumField() {
			if scanType(t.Field(i).Type) {
				return true
			}
		}
		return false
	default:
		return true
	}
}

func (a *Arena) allocSlow(size, align uintptr) unsafe.Pointer {
	if p := a.bump(size, align); p != nil {
		return p
	}
	if size > a.chunkSize/4 || align > a.chunkSize/4 {
		if size > maxAlloc-align {
			panic(fmt.Sprintf("arena: %d-byte allocation is too large", size))
		}
		c, ok := a.takeSpare(size + align - 1)
		if !ok {
			c = a.newChunk(size + align - 1)
		}
		a.large = append(a.large, c)
		return unsafe.Add(c.base, -uintptr(c.base)&(align-1))
	}
	if a.cur+1 == len(a.chunks) {
		a.chunks = append(a.chunks, a.newChunk(a.chunkSize))
	}
	if a.cur >= 0 {
		a.chunks[a.cur].used = a.off
	}
	a.cur++
	c := a.chunks[a.cur]
	a.base, a.off, a.limit = c.base, 0, c.size
	return a.bump(size, align)
}

func (a *Arena) bump(size, align uintptr) unsafe.Pointer {
	pad := -(uintptr(a.base) + a.off) & (align - 1)
	if a.base != nil && a.off+pad <= a.limit && size <= a.limit-a.off-pad {
		p := unsafe.Add(a.base, a.off+pad)
		a.off += pad + size
		return p
	}
	return nil
}

func (a *Arena) newChunk(size uintptr) chunk {
	if a.mapped {
		size = roundUp(size, pageSize)
		p, err := mapChunk(size)
		if err != nil {
			panic(fmt.Errorf("arena: mmap %d bytes: %w", size, err))
		}
		return chunk{base: p, size: size}
	}
	buf := make([]byte, size)
	return chunk{base: unsafe.Pointer(unsafe.SliceData(buf)), size: size}
}

func (a *Arena) release(c chunk) {
	if !a.mapped {
		return
	}
	if err := unmapChunk(c.base, c.size); err != nil {
		panic(fmt.Errorf("arena: munmap: %w", err))
	}
}

func (a *Arena) retire(c chunk) {
	if err := protectChunk(c.base, c.size); err != nil {
		panic(fmt.Errorf("arena: mprotect: %w", err))
	}
	a.retired = append(a.retired, c)
	a.quarantine += c.size
	drop := 0
	for a.quarantine > quarantineBytes && drop < len(a.retired)-1 {
		a.release(a.retired[drop])
		a.quarantine -= a.retired[drop].size
		drop++
	}
	if drop > 0 {
		a.retired = append(a.retired[:0], a.retired[drop:]...)
	}
}

func (a *Arena) takeSpare(size uintptr) (chunk, bool) {
	best := -1
	for i, c := range a.spare {
		if c.size >= size && c.size <= 2*size && (best < 0 || c.size < a.spare[best].size) {
			best = i
		}
	}
	if best < 0 {
		return chunk{}, false
	}
	c := a.spare[best]
	last := len(a.spare) - 1
	a.spare[best], a.spare[last] = a.spare[last], chunk{}
	a.spare = a.spare[:last]
	return c, true
}

func (a *Arena) dropLarge(keep int) {
	budget := spareChunks * a.chunkSize
	for _, c := range a.spare {
		budget -= min(budget, c.size)
	}
	for i := len(a.large) - 1; i >= keep; i-- {
		c := a.large[i]
		switch {
		case a.mapped:
			a.retire(c)
		case a.opts.Debug:
			a.poison(c.base, c.size)
		case c.size <= budget:
			budget -= c.size
			a.spare = append(a.spare, c)
		}
		a.large[i] = chunk{}
	}
	a.large = a.large[:keep]
}

func (a *Arena) poison(p unsafe.Pointer, n uintptr) {
	if !a.opts.Debug || n == 0 {
		return
	}
	s := unsafe.Slice((*byte)(p), n)
	s[0] = poisonByte
	for i := 1; i < len(s); i *= 2 {
		copy(s[i:], s[:i])
	}
}

func growCap(old, need int) int {
	c := old
	if c < 256 {
		c *= 2
	} else {
		c += c/4 + 192
	}
	return max(c, need, 4)
}

func roundUp(n, to uintptr) uintptr {
	return (n + to - 1) &^ (to - 1)
}
