// Package arena allocates many small values that live for one request, frame
// or batch and are freed together by one Reset.
//
// Arena holds differently typed, pointer-free values in []byte chunks that the
// garbage collector does not scan; its typed calls refuse element types that
// contain pointers. Ordinary Go values may point into an Arena: strings from
// String and slices from Clone can be stored in normal structs, and stay valid
// until Reset.
//
// Slab[T] is a typed chunked arena for a single type T that may contain Go
// pointers (such as AST nodes). Its chunks are []T slices scanned by the GC
// and cleared by Reset.
//
// Neither Arena nor Slab is safe for concurrent use; Pool hands out one Arena
// per goroutine or request.
package arena
