package wsframe

import (
	"bytes"
	"testing"
	"unicode/utf8"
)

// TestUTF8MixedStreaming interleaves ASCII, CJK, emoji and 2-byte sequences
// and validates them across every chunk size, comparing against the standard
// library on both valid and corrupted inputs.
func TestUTF8MixedStreaming(t *testing.T) {
	unit := []byte("a你好β😀b世界cé🎉d")
	base := bytes.Repeat(unit, 2000)
	if !utf8.Valid(base) {
		t.Fatal("test seed is not valid UTF-8")
	}
	for _, chunk := range []int{1, 2, 3, 5, 7, 13, 64, 4096} {
		v := &utf8State{}
		pos := 0
		for pos < len(base) {
			end := pos + chunk
			if end > len(base) {
				end = len(base)
			}
			if idx := v.validateFast(base[pos:end]); idx >= 0 {
				t.Fatalf("chunk %d: false rejection at global %d", chunk, pos+idx)
			}
			pos = end
		}
		if v.need != 0 {
			t.Fatalf("chunk %d: left pending sequence", chunk)
		}
	}

	// Corrupt one continuation byte and confirm rejection regardless of
	// where the chunk boundary falls relative to the damaged code point.
	for damageAt := 0; damageAt < len(unit); damageAt++ {
		bad := bytes.Repeat(unit, 4)
		// Force an illegal byte (stray continuation) at this position.
		bad[damageAt] = 0x80
		if utf8.Valid(bad) {
			continue // some positions already invalid in isolation
		}
		v := &utf8State{}
		rejected := false
		pos := 0
		for pos < len(bad) && !rejected {
			end := pos + 1
			if idx := v.validateFast(bad[pos:end]); idx >= 0 {
				rejected = true
			}
			pos = end
		}
		if !rejected {
			t.Fatalf("damage at %d not detected byte-by-byte", damageAt)
		}
	}
}
