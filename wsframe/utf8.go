package wsframe

import "unsafe"

// utf8State is the incremental state of a streaming UTF-8 validator.
//
// Validation follows the structural rules of RFC 3629 (which match RFC 6455
// section 5.6). State is carried across network reads and across frame
// fragments, so a multi-byte code point split over any number of one-byte
// deliveries is still classified correctly.
//
// The zero value is a fresh validator in the accept state.
type utf8State struct {
	// need is the number of continuation bytes still expected for the
	// in-flight code point. Zero means we are between code points.
	need uint8
	// cp accumulates the decoded code point.
	cp uint32
	// min/max are the inclusive legal range of the next byte.
	min uint8
	max uint8
}

// reset returns the validator to its initial accept state.
func (v *utf8State) reset() {
	*v = utf8State{}
}

// start loads the expectations for a leading byte c. It returns false if c is
// not a legal leading byte.
func (v *utf8State) start(c byte) bool {
	switch {
	case c >= 0xC2 && c <= 0xDF:
		v.need, v.cp, v.min, v.max = 1, uint32(c&0x1F), 0x80, 0xBF
	case c == 0xE0:
		v.need, v.cp, v.min, v.max = 2, 0, 0xA0, 0xBF
	case c >= 0xE1 && c <= 0xEC:
		v.need, v.cp, v.min, v.max = 2, uint32(c&0x0F), 0x80, 0xBF
	case c == 0xED:
		// U+D800..U+DFFF surrogates are forbidden: second byte <= 0x9F.
		v.need, v.cp, v.min, v.max = 2, 0x0D, 0x80, 0x9F
	case c >= 0xEE && c <= 0xEF:
		v.need, v.cp, v.min, v.max = 2, uint32(c&0x0F), 0x80, 0xBF
	case c == 0xF0:
		// Reject overlong 4-byte forms: second byte >= 0x90.
		v.need, v.cp, v.min, v.max = 3, 0, 0x90, 0xBF
	case c >= 0xF1 && c <= 0xF3:
		v.need, v.cp, v.min, v.max = 3, uint32(c&0x07), 0x80, 0xBF
	case c == 0xF4:
		// Reject code points above U+10FFFF: second byte <= 0x8F.
		v.need, v.cp, v.min, v.max = 3, 0x0F, 0x80, 0x8F
	default:
		// 0x80..0xBF continuation without a leader, 0xC0/0xC1 overlong,
		// and 0xF5..0xFF are all illegal here.
		return false
	}
	return true
}

// validate is the general, fully general structural path. It handles every
// legal and illegal sequence, including sequences split across calls. It
// returns the byte index of the first invalid byte relative to b, or -1 when
// every consumed byte is legal so far.
func (v *utf8State) validate(b []byte) int {
	i, n := 0, len(b)
	for i < n {
		c := b[i]
		if v.need == 0 {
			if c < 0x80 {
				i++
				continue
			}
			if !v.start(c) {
				return i
			}
			i++
			continue
		}
		if c < v.min || c > v.max {
			return i
		}
		v.cp = (v.cp << 6) | uint32(c&0x3F)
		v.need--
		v.min, v.max = 0x80, 0xBF
		i++
	}
	return -1
}

const highBitMask uint64 = 0x8080808080808080

// legalTriple reports whether a three-byte sequence is structurally valid.
//
//go:nosplit
func legalTriple(c0, c1, c2 byte) bool {
	if c1 < 0x80 || c1 > 0xBF || c2 < 0x80 || c2 > 0xBF {
		return false
	}
	switch {
	case c0 == 0xE0:
		return c1 >= 0xA0 // overlong guard
	case c0 == 0xED:
		return c1 <= 0x9F // surrogate guard
	case c0 >= 0xE1 && c0 <= 0xEF:
		return true
	default:
		return false
	}
}

// validateFast is the hot streaming entry point with identical semantics to
// validate, but with two bulk fast paths over an unsafe base pointer:
//
//   - runs of ASCII bytes are skipped eight bytes at a time;
//   - runs of complete three-byte code points (the common CJK case) are
//     validated four characters per iteration so the independent range
//     checks can issue in parallel.
//
// Everything else (2- and 4-byte sequences, code points split on a call
// boundary, and any invalid byte) drops into the general structural step,
// which carries the cross-call state.
func (v *utf8State) validateFast(b []byte) int {
	i, n := 0, len(b)
	if n == 0 {
		return -1
	}
	base := unsafe.Pointer(unsafe.SliceData(b))

	for i < n {
		// Only run bulk paths between code points; a partial code point left
		// by a previous call is finished through the general step.
		if v.need != 0 {
			c := b[i]
			if c < v.min || c > v.max {
				return i
			}
			v.cp = (v.cp << 6) | uint32(c&0x3F)
			v.need--
			v.min, v.max = 0x80, 0xBF
			i++
			continue
		}

		// ASCII fast path: whole words with no high bit set.
		for i+8 <= n {
			w := *(*uint64)(unsafe.Add(base, i))
			if w&highBitMask != 0 {
				break
			}
			i += 8
		}
		for i < n && b[i] < 0x80 {
			i++
		}
		if i >= n {
			return -1
		}

		// If the next byte is not a three-byte leader, hand it to the
		// general structural step (2/4-byte leader or an invalid byte).
		if b[i] < 0xE0 || b[i] > 0xEF {
			if !v.start(b[i]) {
				return i
			}
			i++
			continue
		}

		// Three-byte (CJK) fast path: four complete code points per
		// iteration so the independent range and leader checks can issue in
		// parallel on a superscalar core. The loop stops at the first
		// non-triple boundary, after which control returns to the top for
		// ASCII or general handling.
		advanced := false
		for i+12 <= n {
			p := unsafe.Add(base, i)
			t0 := (*[3]byte)(p)
			t1 := (*[3]byte)(unsafe.Add(p, 3))
			t2 := (*[3]byte)(unsafe.Add(p, 6))
			t3 := (*[3]byte)(unsafe.Add(p, 9))
			if !legalTriple(t0[0], t0[1], t0[2]) ||
				!legalTriple(t1[0], t1[1], t1[2]) ||
				!legalTriple(t2[0], t2[1], t2[2]) ||
				!legalTriple(t3[0], t3[1], t3[2]) {
				break
			}
			i += 12
			advanced = true
		}
		for i+3 <= n {
			t := (*[3]byte)(unsafe.Add(base, i))
			if !legalTriple(t[0], t[1], t[2]) {
				break
			}
			i += 3
			advanced = true
		}
		if advanced {
			// Reclassify from the top so an ASCII run following the CJK run
			// is handled by the ASCII fast path rather than misread.
			continue
		}

		if i >= n {
			return -1
		}

		// A three-byte leader whose triple is incomplete at the chunk end,
		// or structurally invalid: the general step sets cross-call state or
		// rejects it.
		if !v.start(b[i]) {
			return i
		}
		i++
	}
	return -1
}
