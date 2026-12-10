package wsframe

import (
	"bytes"
	"testing"
	"unsafe"
)

// discardHandler drops everything so benchmarks measure the parser hot path
// rather than event handling.
type discardHandler struct{}

func (discardHandler) OnMessageStart(Opcode)     {}
func (discardHandler) OnMessagePayload([]byte)   {}
func (discardHandler) OnMessageEnd()             {}
func (discardHandler) OnPing([]byte)             {}
func (discardHandler) OnPong([]byte)             {}
func (discardHandler) OnClose(CloseCode, []byte) {}

func makeMaskedFrame(fb *frameBuilder, opcode Opcode, payload []byte) []byte {
	return fb.frame(true, opcode, payload, true)
}

// BenchmarkParserThroughput measures end-to-end parsing of large masked
// frames: header decode, unmask, UTF-8 validation, and event dispatch.
func BenchmarkParserThroughput(b *testing.B) {
	sizes := map[string][]byte{
		"ASCII": bytes.Repeat([]byte("the quick brown fox "), 1<<14),
		"Mixed": append(
			bytes.Repeat([]byte("transcript "), 1<<13),
			bytes.Repeat([]byte("你好世界"), 1<<12)...,
		),
		"CJK": bytes.Repeat([]byte("你好世界"), 1<<14),
	}
	for name, payload := range sizes {
		// Build a private wire buffer per sub-benchmark and parse copies,
		// because the parser unmaskes its input in place.
		wire := makeMaskedFrame(newFrameBuilder(), OpText, payload)
		b.Run(name, func(b *testing.B) {
			b.SetBytes(int64(len(payload)))
			b.ReportAllocs()
			work := make([]byte, len(wire))
			for i := 0; i < b.N; i++ {
				copy(work, wire)
				p := New(discardHandler{}, Config{})
				if _, err := p.Write(work); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkParserChunked forces small network reads to measure the segmented
// path that the production access service actually experiences.
func BenchmarkParserChunked(b *testing.B) {
	payload := bytes.Repeat([]byte("abc你好def"), 1<<14)
	wire := makeMaskedFrame(newFrameBuilder(), OpText, payload)
	work := make([]byte, len(wire))
	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		copy(work, wire)
		p := New(discardHandler{}, Config{})
		for pos := 0; pos < len(work); {
			k := 64
			if pos+k > len(work) {
				k = len(work) - pos
			}
			if _, err := p.Write(work[pos : pos+k]); err != nil {
				b.Fatal(err)
			}
			pos += k
		}
	}
}

// BenchmarkUnmask isolates the masking-removal hot path.
func BenchmarkUnmask(b *testing.B) {
	buf := make([]byte, 1<<20)
	key := uint32(0x210fc7bb)
	b.SetBytes(int64(len(buf)))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		unmask(buf, key, 0)
	}
}

// BenchmarkUTF8Validation isolates streaming UTF-8 validation.
func BenchmarkUTF8Validation(b *testing.B) {
	cases := map[string][]byte{
		"ASCII": bytes.Repeat([]byte("a"), 1<<20),
		"CJK":   bytes.Repeat([]byte("你好世界"), 1<<20/12),
	}
	for name, buf := range cases {
		b.Run(name, func(b *testing.B) {
			b.SetBytes(int64(len(buf)))
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				v := &utf8State{}
				if idx := v.validateFast(buf); idx >= 0 {
					b.Fatal("invalid")
				}
			}
		})
	}
}

// TestParserStateSize documents the fixed per-connection parser footprint,
// which must stay comfortably under 4 KiB to hold 100k idle connections.
func TestParserStateSize(t *testing.T) {
	size := unsafe.Sizeof(Parser{})
	t.Logf("Parser struct size = %d bytes", size)
	if size > 4096 {
		t.Fatalf("parser state %d exceeds 4 KiB per connection", size)
	}
	// The session adds its own bounded buffers but no per-message heap growth.
	ssize := unsafe.Sizeof(Session{})
	t.Logf("Session struct size = %d bytes", ssize)
}
