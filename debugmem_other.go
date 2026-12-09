//go:build !(linux || darwin)

package arena

import (
	"errors"
	"unsafe"
)

var pageSize uintptr

var errNoMmap = errors.New("arena: mmap is not supported on this platform")

func mapChunk(uintptr) (unsafe.Pointer, error) { return nil, errNoMmap }

func unmapChunk(unsafe.Pointer, uintptr) error { return errNoMmap }

func protectChunk(unsafe.Pointer, uintptr) error { return errNoMmap }
