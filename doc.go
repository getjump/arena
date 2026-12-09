// Package arena allocates many small pointer-free values that live for one
// request, frame or batch and are freed together by one Reset.
//
// Arena memory is not scanned by the garbage collector, so the typed calls
// refuse element types that contain pointers, including string and slices.
// Ordinary Go values may point into an arena: strings from String and slices
// from Clone can be stored in normal structs, and stay valid until Reset.
//
// An Arena is not safe for concurrent use; a Pool hands out one arena per
// goroutine or request.
package arena
