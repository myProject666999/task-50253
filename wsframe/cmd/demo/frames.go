package main

import (
	"encoding/binary"
	"math/rand"

	"wsframe"
)

// frameBuilder encodes masked RFC 6455 client frames for the demo. It mirrors
// the test helper but lives outside _test.go so the command can use it.
type frameBuilder struct {
	rng *rand.Rand
}

func newFrameBuilder(rng *rand.Rand) *frameBuilder { return &frameBuilder{rng: rng} }

func (fb *frameBuilder) frame(fin bool, opcode wsframe.Opcode, payload []byte, mask bool) []byte {
	var b0 byte
	if fin {
		b0 |= 0x80
	}
	out := []byte{b0 | byte(opcode), 0}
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
	body := append([]byte(nil), payload...)
	if mask {
		out[1] |= 0x80
		var key [4]byte
		for i := range key {
			key[i] = byte(fb.rng.Intn(256))
		}
		out = append(out, key[:]...)
		for i := range body {
			body[i] ^= key[i&3]
		}
	}
	return append(out, body...)
}

func (fb *frameBuilder) close(code wsframe.CloseCode, reason []byte) []byte {
	body := []byte{byte(code >> 8), byte(code)}
	body = append(body, reason...)
	return fb.frame(true, wsframe.OpClose, body, true)
}
