//go:build linux || darwin

package arena

import (
	"syscall"
	"unsafe"
)

var pageSize = uintptr(syscall.Getpagesize())

func mapChunk(n uintptr) (unsafe.Pointer, error) {
	b, err := syscall.Mmap(-1, 0, int(n), syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_ANON|syscall.MAP_PRIVATE)
	if err != nil {
		return nil, err
	}
	return unsafe.Pointer(unsafe.SliceData(b)), nil
}

func unmapChunk(p unsafe.Pointer, n uintptr) error {
	return syscall.Munmap(unsafe.Slice((*byte)(p), n))
}

func protectChunk(p unsafe.Pointer, n uintptr) error {
	return syscall.Mprotect(unsafe.Slice((*byte)(p), n), syscall.PROT_NONE)
}
