//go:build !amd64

package wsframe

import "unsafe"

// contBytesInRange is the portable fallback used off amd64.
func contBytesInRange(base unsafe.Pointer, n int) bool {
	p := base
	for i := 0; i < n; i++ {
		b := *(*byte)(unsafe.Add(p, i))
		if b < 0x80 || b > 0xBF {
			return false
		}
	}
	return true
}
