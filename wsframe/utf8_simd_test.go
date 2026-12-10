package wsframe

import (
	"testing"
	"unsafe"
)

func TestContBytesInRange(t *testing.T) {
	// Exhaustively cross-check the SIMD/portable range routine against a
	// scalar reference across sizes (forcing vector + tail interactions) and
	// every fault position.
	for n := 0; n <= 200; n++ {
		buf := make([]byte, n)
		for i := range buf {
			buf[i] = 0x80 + byte(i%0x40) // all in range
		}
		if !contBytesInRange(unsafe.Pointer(unsafe.SliceData(buf)), n) {
			t.Fatalf("n=%d all-valid rejected", n)
		}
		// Inject one out-of-range byte at each position.
		for pos := 0; pos < n; pos++ {
			bad := append([]byte(nil), buf...)
			// Alternate a below-range and above-range value.
			if pos%2 == 0 {
				bad[pos] = 0x7F
			} else {
				bad[pos] = 0xC0
			}
			if contBytesInRange(unsafe.Pointer(unsafe.SliceData(bad)), n) {
				t.Fatalf("n=%d pos=%d fault not detected", n, pos)
			}
		}
	}

	// A large buffer crossing many 32-byte vector iterations.
	big := make([]byte, 4096)
	for i := range big {
		big[i] = 0xBF
	}
	if !contBytesInRange(unsafe.Pointer(unsafe.SliceData(big)), len(big)) {
		t.Fatal("large valid buffer rejected")
	}
	big[4000] = 0x80 - 1
	if contBytesInRange(unsafe.Pointer(unsafe.SliceData(big)), len(big)) {
		t.Fatal("large buffer fault not detected")
	}
}
