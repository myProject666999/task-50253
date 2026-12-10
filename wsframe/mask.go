package wsframe

import "unsafe"

// unmask reverses the RFC 6455 client masking in place. key is the four-byte
// masking key as it appears on the wire, and off is the number of payload
// bytes already processed for this frame: masking position is measured from
// the start of the frame payload, so a payload split across network reads
// still unmasked correctly.
//
// The hot loop XORs an eight-byte word at a time. The four-byte key is
// duplicated into an eight-byte pattern; because the pattern period divides
// eight, every byte lands on the correct key byte regardless of alignment.
// On amd64 the assembly implementation uses AVX2 when available.
// avx2Threshold is the payload size above which the AVX2 routine wins. Below
// it, the fixed cost of the vector setup and VZEROUPPER exceeds the savings,
// so the portable word-at-a-time implementation is faster on the small reads
// that dominate a segmented real-world connection.
const avx2Threshold = 96

func unmask(buf []byte, key uint32, off int) {
	if len(buf) == 0 {
		return
	}
	if useAVX2 && len(buf) >= avx2Threshold {
		unmaskAVX2At(buf, key, off)
		return
	}
	unmaskGo(buf, key, off)
}

// keyWord duplicates the four-byte big-endian masking key into an eight-byte
// XOR pattern. In memory the word is [k0,k1,k2,k3,k0,k1,k2,k3], matching the
// byte-wise masking rule regardless of word alignment.
func keyWord(key uint32) uint64 {
	le := uint64(byteswap32(key))
	return le | le<<32
}

func byteswap32(x uint32) uint32 {
	return x>>24 | (x>>8)&0xFF00 | (x<<8)&0xFF0000 | x<<24
}

func unmaskGo(buf []byte, key uint32, off int) {
	n := len(buf)
	p := unsafe.Pointer(unsafe.SliceData(buf))
	// Handle the unaligned head so the word loop starts at a payload offset
	// congruent to zero mod 8 relative to the frame payload.
	i := 0
	if off&7 != 0 {
		limit := 8 - (off & 7)
		if limit > n {
			limit = n
		}
		for ; i < limit; i++ {
			*(*byte)(unsafe.Add(p, i)) ^= keyByte(key, off+i)
		}
	}
	kw := keyWord(key)
	for ; i+8 <= n; i += 8 {
		q := (*uint64)(unsafe.Add(p, i))
		*q ^= kw
	}
	for ; i < n; i++ {
		*(*byte)(unsafe.Add(p, i)) ^= keyByte(key, off+i)
	}
}

// keyByte returns the masking key byte for payload position pos. The parser
// stores the four wire key bytes packed big-endian in key, so wire key byte j
// is (key >> (8*(3-j))) & 0xff.
func keyByte(key uint32, pos int) byte {
	switch pos & 3 {
	case 0:
		return byte(key >> 24)
	case 1:
		return byte(key >> 16)
	case 2:
		return byte(key >> 8)
	default:
		return byte(key)
	}
}
