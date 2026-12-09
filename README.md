# arena

A region allocator for Go request-scoped data: many small, differently typed,
pointer-free values that are built for one request, frame or batch and dropped
together by one `Reset`. Allocations in the arena create no GC work. Pure Go,
no cgo, no `GOEXPERIMENT`, no dependencies, Go 1.23+.

```
go get github.com/getjump/arena
```

Optional static check for CI (separate module, so the library stays
dependency-free):

```
go install github.com/getjump/arena/cmd/allocvet@latest
go vet -vettool=$(go env GOPATH)/bin/allocvet ./...
```

## When it helps, and when it does not

The arena is a convenience tool, not a speed trick. Use it when a request
builds a lot of variable-length pieces (strings, `[]int32`, `[]byte`, small
structs) that all die together, and you want to keep ordinary Go types in your
structs instead of rewriting the data model to offsets into shared buffers.

Do not use it when:

- the data is one pointer-free type: a reused slice (`s = s[:0]`) is a typed
  arena already and is just as fast (numbers below);
- the values hold pointers to Go objects: `Arena` refuses them (see the rule
  below); use `Slab[T]` instead if you want chunked allocation for a single
  pointer-containing type such as AST nodes;
- the data outlives the request: that is what the GC is for.

Careful hand-written buffer reuse is still faster than the arena. The arena
buys most of that speed while the code keeps `string` and `[]T` fields.

## Example

```go
var arenas = arena.NewPool(arena.Options{ChunkSize: 1 << 20}, 64)

type Record struct {
	ID      int64
	Name    string
	Tags    []int32
	Payload []byte
}

func handle(in []Input, recs []Record) int64 {
	a := arenas.Get()
	defer arenas.Put(a)

	recs = recs[:0]
	for _, w := range in {
		recs = append(recs, Record{
			ID:      w.ID,
			Name:    a.StringFromBytes(w.Name),
			Tags:    arena.Clone(a, w.Tags),
			Payload: arena.Clone(a, w.Payload),
		})
	}
	defer clear(recs)
	return process(recs)
}
```

The `Record` values live in ordinary Go memory (here a slice the caller
reuses); their fields point into the arena. That direction is safe: the GC sees
those pointers and keeps the arena chunks alive. The other direction is not,
see below.

## Structs with pointers: `Slab[T]`

When the request-scoped values themselves hold Go pointers (AST nodes with
child pointers, `string` or `interface` fields), `Arena` cannot store them.
`Slab[T]` is a typed chunked arena backed by ordinary `[]T` slices, so the GC
scans live elements normally and `Reset` clears them to drop references:

```go
type scratch struct {
	nodes arena.Slab[Node]
	bytes *arena.Arena
}

var scratches = sync.Pool{New: func() any {
	return &scratch{bytes: arena.New(arena.Options{})}
}}
```

The zero value of `Slab[T]` is ready to use; put several slabs and an `Arena`
in one scratch struct when a parser or request handler needs both.

## API

| Call | Does |
|---|---|
| `New(Options)` | new arena; `ChunkSize` (default 64 KiB, at least 1 KiB), `RetainChunks` (default 16), `Debug` |
| `Alloc[T](a)` | zeroed `*T` |
| `MakeSlice[T](a, len, cap)` | zeroed slice |
| `Grow[T](a, s, n)` | ensures room for `n` more elements, growing in place at arena top |
| `Append[T](a, s, vs...)` | grows in place when `s` ends at the arena top |
| `Clone[T](a, s)` | copy of a slice |
| `a.String(s)` | copy of a string |
| `a.StringFromBytes(b)` | string with a copy of `b`, without `unsafe` in your code |
| `a.Mark()`, `a.Release(m)` | drop everything allocated after the mark |
| `a.Reset()` | drop everything, keep the chunks for reuse |
| `a.Free()` | drop everything and the chunks |
| `a.Stats()` | used and reserved bytes, chunk counts |
| `NewPool(opts, max)` | goroutine-safe pool of at most `max` idle arenas |
| `p.Get()`, `p.Put(a)` | `Put` resets the arena; extra arenas are freed |
| `Slab[T]` / `NewSlab[T](n)` | typed chunked arena for any `T` (pointers allowed); zero value ready |
| `s.Alloc()`, `s.MakeSlice`, `s.Grow`, `s.Append`, `s.Clone`, `s.Reset`, `s.Free`, `s.Stats` | `Slab[T]` operations; `Reset` clears elements for GC and keeps up to 16 chunks |

An `Arena` is not goroutine-safe: use one per goroutine or request. `Pool` is
safe for concurrent use and, unlike `sync.Pool`, keeps its arenas across GC
cycles, so their chunks are not reallocated after every collection. For hot
per-element loops where even the generic `Append` call overhead matters, grow
with `Grow` and use the built-in `append` (`if len(s) == cap(s) { s = arena.Grow(a, s, 1) }; s = append(s, v)`).

Allocations larger than a quarter of `ChunkSize` get their own chunk. When
`Reset` or `Release` drops them, up to eight chunks' worth are kept for reuse
and the rest go back to the GC. `Reset` keeps at most `RetainChunks` regular
chunks, so one unusually large request does not pin its memory in a pooled
arena forever. Raise it if a normal request needs more than
`RetainChunks * ChunkSize` bytes, or the arena will reallocate chunks on every
request.

## Pointers and the rule

Why two types (`Arena` and `Slab[T]`) exist comes down to how the Go GC finds
pointers:

- **Go heap -> `Arena` is safe.** Storing a `string` from `a.String` or a `[]T`
  from `arena.Clone` inside an ordinary Go struct works because the GC sees the
  pointer in the Go struct and keeps the backing `[]byte` chunk alive.
- **`Arena` -> Go heap is forbidden.** Arena chunks are `[]byte`, which the GC
  marks noscan and never inspects. Any pointer stored *inside* an `Arena`
  (`*T`, `string`, slice, map, channel, func, interface, `unsafe.Pointer`) is
  invisible to the GC, so its target could be collected while still referenced.
  Every typed `Arena` call therefore checks `T` at run time (and `cmd/allocvet`
  checks it statically at `go vet` time) and rejects pointer-containing types.
  Link values inside an `Arena` by `int32` index.
- **`Slab[T]` allows pointers.** Its chunks are typed `[]T` slices with a full
  GC pointer bitmap, so pointers inside `T` stay live until `Reset` clears
  them. Use `Slab[T]` for pointer-rich nodes of one type; use `Arena` for
  variable-length, differently typed pointer-free data (`string` bytes,
  `[]int32`, `[]byte`, flat structs) where you want zero GC scan work.

The type check on `Arena` is four pointer comparisons per call for the four
most recent element types, and a per-arena map lookup beyond that; `reflect`
runs once per type.

Strings and slices from the arena are valid until `Reset`, a `Release` past
them, or `Free`. After that their memory is reused, and a stale string silently
changes. `Options{Debug: true}` turns this into a crash:

- on Linux and macOS chunks come from `mmap`, and `Reset` makes them
  inaccessible (`mprotect`), so a stale read faults at the bad line. Up to
  64 MiB of retired chunks stay protected, older ones are unmapped;
- elsewhere, and for memory dropped by `Release`, it is filled with `0xA5`.

Debug mode is for tests and staging: it maps fresh chunks after every `Reset`.

## Numbers

Apple M4 Pro (14 cores), Go 1.27.5, `RunParallel` on all cores, a 256 MiB
pointer-rich live heap kept in the background, medians of 6 runs, 2026-12-09.
`gc-cpu` is GC CPU time per request from `runtime/metrics`. The run started at
load average 3.8; other jobs raised it during the later `BinaryTrees` and
`JSONTree` runs. For every row below the 6 runs stay within 8% of the median.

`Records`: each request builds 256 records with a `string`, a `[]int32` and a
`[]byte` of varying length:

| Variant | ns/request | gc-cpu ns/request | p99 latency |
|---|---|---|---|
| plain Go, `make` per field | 8 700 | 10 100 | 860 us |
| plain Go, records slice from `sync.Pool` | 7 400 | 6 600 | 830 us |
| fields in an arena from `arena.Pool` | 720 | 0 | 15 us |
| hand-written buffers, same field types | 480 | 0 | 9 us |
| hand-written `uint32` offsets | 430 | 0 | 9 us |

Single-type controls, where a reused slice is already an arena:

| Workload | pointer per node | reused slice | arena |
|---|---|---|---|
| binary tree, depth 12, `int32` links | 28 us (`new`) | 2.1 us (`sync.Pool`) | 2.1 us |
| JSON DOM, 61 KB, 7 400 nodes | 109 us | 14.4 us (`sync.Pool`) | 14.0 us |

Pointer-free layout, not the arena, removes GC scanning: noscan memory is
nearly free for the GC wherever it lives. The arena removes per-object
allocation, and in the `Records` case that also removes almost all GC work.

Reproduce:

```
go test -run '^$' -bench 'Records|BinaryTrees|JSONTree' -count 6 ./bench
```

`bench/` also has `encoding/json`, pointer DOM and HTTP handler variants for
comparison.

## Verification

`scripts/check.sh` runs `gofmt`, `go vet`, tests under `-race`, `checkptr`
and `GODEBUG=gccheckmark=1`, `go vet` for Windows, BSD and wasm targets, and a
fuzzed model test (`FuzzModel`) that checks every slice, string and mark
against plain Go copies through `Append`, `Clone`, `Mark`, `Release` and
`Reset`, in normal and both debug modes. CI runs the same on Linux and macOS
with Go 1.23 and the latest release.

## Prior art

`GOEXPERIMENT=arenas` (on hold, golang/go#51317) had runtime support, so one
arena could hold arbitrary pointer-containing types. In exchange it required a
non-standard build flag, allocated 8 MiB spans, offered `Free` without `Reset`
or pooling, and faulted in production on a stale pointer. Memory regions
(golang/go discussion #70257) are an early design draft.

This package works in plain Go without build flags, reuses 64 KiB chunks via
`Reset`, `Mark`/`Release` and `Pool`, keeps production leaks safe on heap
chunks while turning them into `mprotect` faults under `Debug: true`, and
handles pointer-containing structs via `Slab[T]`.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md).

## License

MIT, see [LICENSE](LICENSE).
