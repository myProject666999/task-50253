//go:build amd64

package wsframe

import "unsafe"

// contBytesInRangeAVX2 reports whether every byte is in [0x80,0xBF].
// Implemented in utf8_amd64.s.
//
//go:noescape
func contBytesInRangeAVX2(base unsafe.Pointer, n uintptr) bool

// contBytesInRange is the amd64 entry point used by the validator.
func contBytesInRange(base unsafe.Pointer, n int) bool {
	if n <= 0 {
		return true
	}
	return contBytesInRangeAVX2(base, uintptr(n))
}
