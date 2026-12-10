//go:build !amd64

package wsframe

// On architectures without the AVX2 fast path the portable Go implementation
// is always used; useAVX2 is false so unmask never reaches this stub. It
// exists only to satisfy the shared call site.
const useAVX2 = false

func unmaskAVX2At(buf []byte, key uint32, off int) {
	unmaskGo(buf, key, off)
}
