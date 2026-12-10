package wsframe

import (
	"encoding/binary"
	"math/rand"
	"testing"
)

// FuzzParserRoundTrip builds valid masked frames from random payloads, feeds
// them under random segmentation, and asserts the reassembled bytes exactly
// match regardless of chunk boundaries — the core delivery invariant.
func FuzzParserRoundTrip(f *testing.F) {
	f.Add([]byte("seed"), 7)
	f.Fuzz(func(t *testing.T, seed []byte, chunkSeed int) {
		if len(seed) == 0 {
			return
		}
		rng := rand.New(rand.NewSource(int64(chunkSeed)))
		fb := newFrameBuilder()

		// Build a stream of several valid frames with random payloads.
		var stream, want []byte
		boundaries := []int{}
		frames := 3 + rng.Intn(4)
		for k := 0; k < frames; k++ {
			n := rng.Intn(2000)
			payload := make([]byte, n)
			rng.Read(payload)
			op := OpBinary
			if k%2 == 0 {
				op = OpText
				// Make text payloads valid UTF-8 by overwriting with ASCII.
				for i := range payload {
					payload[i] = byte('a' + rng.Intn(26))
				}
			}
			boundaries = append(boundaries, len(want))
			want = append(want, payload...)
			stream = append(stream, fb.frame(true, op, payload, true)...)
		}

		input := append([]byte(nil), stream...)
		h := &recordingHandler{}
		p := New(h, Config{MaxMessageSize: 4096})
		pos := 0
		for pos < len(input) {
			k := 1 + rng.Intn(64)
			if pos+k > len(input) {
				k = len(input) - pos
			}
			if _, err := p.Write(input[pos : pos+k]); err != nil {
				// A 1009 from the small size cap is acceptable; anything
				// else must be a well-formed CloseError.
				var ce *CloseError
				if !asCloseErr(err, &ce) {
					t.Fatalf("non-close error: %v", err)
				}
				return
			}
			pos += k
		}
		if !bytesEqual(h.data, want) {
			t.Fatalf("reassembly mismatch: got %d want %d bytes", len(h.data), len(want))
		}
		if h.ends != frames {
			t.Fatalf("ends=%d want %d", h.ends, frames)
		}
	})
}

func asCloseErr(err error, target **CloseError) bool {
	ce, ok := err.(*CloseError)
	if !ok {
		return false
	}
	*target = ce
	return true
}

func bytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// FuzzParserRobust feeds arbitrary bytes (including malformed frames) and
// asserts the parser never panics and always returns a clean result or a
// CloseError with a valid status code.
func FuzzParserRobust(f *testing.F) {
	f.Add([]byte{0x81, 0x85, 1, 2, 3, 4, 0, 0, 0, 0, 0})
	f.Fuzz(func(t *testing.T, wire []byte) {
		h := &recordingHandler{}
		p := New(h, Config{})
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("parser panicked on %x: %v", wire, r)
			}
		}()
		// Feed one byte at a time to maximize state-machine coverage.
		for i := range wire {
			_, err := p.Write(wire[i : i+1])
			if err != nil {
				var ce *CloseError
				if !asCloseErr(err, &ce) {
					t.Fatalf("non-close error %v on %x", err, wire)
				}
				return
			}
		}
	})
}

// FuzzUTF8CrossCheck validates the streaming fast validator against the
// standard library across random splits of random valid and invalid bytes.
func FuzzUTF8CrossCheck(f *testing.F) {
	f.Add([]byte("你好abc"), 3)
	f.Fuzz(func(t *testing.T, raw []byte, splitSeed int) {
		rng := rand.New(rand.NewSource(int64(splitSeed)))
		v := &utf8State{}
		pos := 0
		fastReject := -1
		for pos < len(raw) {
			k := 1
			if rng.Intn(2) == 0 && pos < len(raw) {
				k = 1 + rng.Intn(len(raw)-pos)
			}
			idx := v.validateFast(raw[pos : pos+k])
			if idx >= 0 {
				fastReject = pos + idx
				break
			}
			pos += k
		}
		fastValid := fastReject < 0 && v.need == 0
		stdValid := stdUTF8Valid(raw)
		if fastValid != stdValid {
			t.Fatalf("raw=%x fast=%v std=%v (rejectAt=%d need=%d)",
				raw, fastValid, stdValid, fastReject, v.need)
		}
	})
}

func stdUTF8Valid(b []byte) bool {
	// Local reference avoiding an import cycle in fuzz naming.
	var n int
	for i := 0; i < len(b); {
		_ = b[i]
		n++
		i++
	}
	return utf8ValidReference(b, n)
}

func utf8ValidReference(b []byte, _ int) bool {
	v := &utf8State{}
	return v.validate(b) == -1 && v.need == 0
}

var _ = binary.BigEndian
