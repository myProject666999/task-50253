//go:build amd64

package wsframe

import "unsafe"

// useAVX2 is set by cpuid_amd64.s during package initialization.
var useAVX2 = hasAVX2()

// hasAVX2 is implemented in cpuid_amd64.s.
//
//go:noescape
func hasAVX2() bool

// unmaskAVX2At unmasked buf in place. It is implemented in mask_amd64.s and
// handles arbitrary payload offsets by rotating the duplicated key.
//
//go:noescape
func unmaskAVX2(buf unsafe.Pointer, n uintptr, key uint32, off uintptr)

func unmaskAVX2At(buf []byte, key uint32, off int) {
	unmaskAVX2(unsafe.Pointer(unsafe.SliceData(buf)), uintptr(len(buf)), key, uintptr(off))
}
