package wsframe

import (
	"encoding/binary"
	"math/rand"
)

// frameBuilder encodes RFC 6455 frames for tests. Client frames are masked by
// default, matching what the parser expects.
type frameBuilder struct {
	rng *rand.Rand
}

func newFrameBuilder() *frameBuilder {
	return &frameBuilder{rng: rand.New(rand.NewSource(1))}
}

// frame encodes one frame. When mask is true a random masking key is applied.
func (fb *frameBuilder) frame(fin bool, opcode Opcode, payload []byte, mask bool) []byte {
	var b0 byte
	if fin {
		b0 |= 0x80
	}
	b0 |= byte(opcode)
	out := []byte{b0, 0}
	n := len(payload)
	switch {
	case n <= 125:
		out[1] = byte(n)
	case n <= 65535:
		out[1] = 126
		ext := make([]byte, 2)
		binary.BigEndian.PutUint16(ext, uint16(n))
		out = append(out, ext...)
	default:
		out[1] = 127
		ext := make([]byte, 8)
		binary.BigEndian.PutUint64(ext, uint64(n))
		out = append(out, ext...)
	}
	body := make([]byte, n)
	copy(body, payload)
	if mask {
		out[1] |= 0x80
		key := [4]byte{
			byte(fb.rng.Intn(256)), byte(fb.rng.Intn(256)),
			byte(fb.rng.Intn(256)), byte(fb.rng.Intn(256)),
		}
		out = append(out, key[:]...)
		for i := range body {
			body[i] ^= key[i&3]
		}
	}
	return append(out, body...)
}

// frameWithKey encodes a frame with a caller-chosen masking key, used when a
// test needs to control alignment across fragments.
func (fb *frameBuilder) frameWithKey(fin bool, opcode Opcode, payload []byte, key [4]byte) []byte {
	// Build the unmasked frame header, set the mask bit, insert the key in
	// its correct position immediately after the length field, then append
	// the masked payload.
	b0 := byte(0)
	if fin {
		b0 |= 0x80
	}
	b0 |= byte(opcode)
	n := len(payload)
	var head []byte
	switch {
	case n <= 125:
		head = []byte{b0, 0x80 | byte(n)}
	case n <= 65535:
		head = []byte{b0, 0x80 | 126, 0, 0}
		binary.BigEndian.PutUint16(head[2:4], uint16(n))
	default:
		head = []byte{b0, 0x80 | 127, 0, 0, 0, 0, 0, 0, 0, 0}
		binary.BigEndian.PutUint64(head[2:10], uint64(n))
	}
	head = append(head, key[:]...)
	body := make([]byte, n)
	copy(body, payload)
	for i := range body {
		body[i] ^= key[i&3]
	}
	return append(head, body...)
}

// rsvFrame sets the given RSV bits (1-3) on an otherwise normal frame.
func (fb *frameBuilder) rsvFrame(rsv uint8, opcode Opcode, payload []byte) []byte {
	out := fb.frame(true, opcode, payload, true)
	out[0] |= (rsv & 7) << 4
	return out
}

// rawLenFrame forces a specific 7-bit length encoding while supplying the
// matching extended field, to test non-minimal encodings and boundaries.
func (fb *frameBuilder) rawLenFrame(opcode Opcode, payload []byte, lenCode byte, ext []byte) []byte {
	b0 := byte(0x80) | byte(opcode)
	b1 := byte(0x80) | lenCode // masked
	out := []byte{b0, b1}
	out = append(out, ext...)
	key := [4]byte{0xDE, 0xAD, 0xBE, 0xEF}
	out = append(out, key[:]...)
	body := make([]byte, len(payload))
	copy(body, payload)
	for i := range body {
		body[i] ^= key[i&3]
	}
	return append(out, body...)
}

// segment splits data into random-sized chunks using the builder's RNG.
func (fb *frameBuilder) segment(data []byte, maxChunk int) [][]byte {
	var chunks [][]byte
	for len(data) > 0 {
		k := 1 + fb.rng.Intn(maxChunk)
		if k > len(data) {
			k = len(data)
		}
		chunks = append(chunks, data[:k])
		data = data[k:]
	}
	return chunks
}
