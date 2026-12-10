package wsframe

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math/rand"
	"strings"
	"testing"
)

// feed pushes data through the parser in the given fixed chunk size to
// simulate arbitrary network segmentation.
func feed(t *testing.T, p *Parser, data []byte, chunk int) {
	t.Helper()
	for len(data) > 0 {
		k := chunk
		if k > len(data) {
			k = len(data)
		}
		if _, err := p.Write(data[:k]); err != nil {
			t.Fatalf("unexpected write error: %v", err)
		}
		data = data[k:]
	}
}

func TestSingleTextMessage(t *testing.T) {
	fb := newFrameBuilder()
	h := &recordingHandler{}
	p := New(h, Config{})
	msg := []byte("hello, 世界")
	feed(t, p, fb.frame(true, OpText, msg, true), 1)
	if len(h.starts) != 1 || h.starts[0] != OpText {
		t.Fatalf("starts = %v", h.starts)
	}
	if !bytes.Equal(h.data, msg) {
		t.Fatalf("data = %q want %q", h.data, msg)
	}
	if h.ends != 1 {
		t.Fatalf("ends = %d", h.ends)
	}
}

func TestSegmentationInvariant(t *testing.T) {
	// The emitted message sequence must not depend on chunk boundaries.
	fb := newFrameBuilder()
	msg := bytes.Repeat([]byte("abc你好def"), 500)
	var stream []byte
	stream = append(stream, fb.frame(true, OpText, msg, true)...)
	stream = append(stream, fb.frame(true, OpBinary, []byte{0, 1, 2, 255}, true)...)
	stream = append(stream, fb.frame(true, OpPing, []byte("hb"), true)...)

	for _, chunk := range []int{1, 2, 3, 7, 64, 4096, len(stream)} {
		// The parser unmaskes in place, so each iteration gets a fresh copy
		// of the wire bytes; otherwise an earlier iteration would leave the
		// stream already unmasked.
		input := append([]byte(nil), stream...)
		h := &recordingHandler{}
		p := New(h, Config{})
		feed(t, p, input, chunk)
		if !bytes.Equal(h.data[:len(msg)], msg) {
			t.Fatalf("chunk %d: text mismatch", chunk)
		}
		if !bytes.Equal(h.data[len(msg):], []byte{0, 1, 2, 255}) {
			t.Fatalf("chunk %d: binary mismatch", chunk)
		}
		if len(h.pings) != 1 || !bytes.Equal(h.pings[0], []byte("hb")) {
			t.Fatalf("chunk %d: ping = %v", chunk, h.pings)
		}
	}
}

func TestFragmentedMessageWithControlFrames(t *testing.T) {
	fb := newFrameBuilder()
	h := &recordingHandler{}
	p := New(h, Config{})
	var stream []byte
	stream = append(stream, fb.frame(false, OpText, []byte("Hel"), true)...)
	stream = append(stream, fb.frame(true, OpPing, []byte("ping1"), true)...)
	stream = append(stream, fb.frame(false, OpContinuation, []byte("lo, 世"), true)...)
	stream = append(stream, fb.frame(true, OpPong, []byte("pong1"), true)...)
	stream = append(stream, fb.frame(true, OpContinuation, []byte("界!"), true)...)
	feed(t, p, stream, 1)
	want := "Hello, 世界!"
	if string(h.data) != want {
		t.Fatalf("data = %q want %q", h.data, want)
	}
	if h.ends != 1 {
		t.Fatalf("ends = %d", h.ends)
	}
	if len(h.pings) != 1 || string(h.pings[0]) != "ping1" {
		t.Fatalf("pings = %v", h.pings)
	}
	if len(h.pongs) != 1 || string(h.pongs[0]) != "pong1" {
		t.Fatalf("pongs = %v", h.pongs)
	}
	// The single start must carry the original opcode, not continuation.
	if len(h.starts) != 1 || h.starts[0] != OpText {
		t.Fatalf("starts = %v", h.starts)
	}
}

func TestControlFrameNotDelayedByLargeMessage(t *testing.T) {
	// A control frame interleaved between fragments is reported as soon as
	// its own bytes arrive, even though the surrounding message is huge.
	fb := newFrameBuilder()
	h := &recordingHandler{}
	p := New(h, Config{})
	big := bytes.Repeat([]byte("x"), 1<<18)
	var stream []byte
	stream = append(stream, fb.frame(false, OpBinary, big, true)...)
	stream = append(stream, fb.frame(true, OpPing, []byte("n"), true)...)
	stream = append(stream, fb.frame(true, OpContinuation, big, true)...)

	// Feed everything except the final fragment, one byte at a time is too
	// slow; use 1024-byte chunks but stop before the last frame.
	cut := len(stream) - len(fb.frame(true, OpContinuation, big, true))
	feed(t, p, stream[:cut], 1024)
	if len(h.pings) != 1 {
		t.Fatalf("ping not delivered while message incomplete: %d", len(h.pings))
	}
	if h.ends != 0 {
		t.Fatal("message ended before final fragment")
	}
	feed(t, p, stream[cut:], 1024)
	if h.ends != 1 {
		t.Fatalf("ends = %d", h.ends)
	}
}

func TestUnmaskedClientFrameRejected(t *testing.T) {
	fb := newFrameBuilder()
	h := &recordingHandler{}
	p := New(h, Config{})
	_, err := p.Write(fb.frame(true, OpText, []byte("x"), false))
	var ce *CloseError
	if !errors.As(err, &ce) || ce.Code != CloseProtocolError {
		t.Fatalf("err = %v, want 1002", err)
	}
}

func TestUTF8CodepointSplitAcrossFragmentsAndReads(t *testing.T) {
	// One CJK character's three bytes split across three fragments, each
	// delivered one byte at a time, must validate as legal.
	fb := newFrameBuilder()
	h := &recordingHandler{}
	p := New(h, Config{})
	cjk := []byte("好") // E5 A5 BD
	if len(cjk) != 3 {
		t.Fatalf("test setup: %d bytes", len(cjk))
	}
	key := [4]byte{1, 2, 3, 4}
	var stream []byte
	stream = append(stream, fb.frameWithKey(false, OpText, cjk[:1], key)...)
	stream = append(stream, fb.frameWithKey(false, OpContinuation, cjk[1:2], key)...)
	stream = append(stream, fb.frameWithKey(true, OpContinuation, cjk[2:], key)...)
	feed(t, p, stream, 1)
	if string(h.data) != "好" || h.ends != 1 {
		t.Fatalf("data=%q ends=%d", h.data, h.ends)
	}
}

func TestInvalidUTF8Closes1007AndKeepsPrefix(t *testing.T) {
	fb := newFrameBuilder()
	h := &recordingHandler{}
	p := New(h, Config{})
	// "abc" then an illegal byte 0xFF
	payload := []byte{'a', 'b', 'c', 0xFF, 'd'}
	_, err := p.Write(fb.frame(true, OpText, payload, true))
	var ce *CloseError
	if !errors.As(err, &ce) || ce.Code != CloseUnsupportedData {
		t.Fatalf("err = %v, want 1007", err)
	}
	if string(h.data) != "abc" {
		t.Fatalf("delivered prefix = %q, want abc (not revoked)", h.data)
	}
}

func TestTruncatedUTF8AtMessageEnd(t *testing.T) {
	fb := newFrameBuilder()
	h := &recordingHandler{}
	p := New(h, Config{})
	// E5 A5 starts a 3-byte sequence but only two bytes arrive, and FIN set.
	payload := []byte{0xE5, 0xA5}
	_, err := p.Write(fb.frame(true, OpText, payload, true))
	var ce *CloseError
	if !errors.As(err, &ce) || ce.Code != CloseUnsupportedData {
		t.Fatalf("err = %v, want 1007", err)
	}
}

func TestSurrogateAndOverlongRejected(t *testing.T) {
	cases := [][]byte{
		{0xED, 0xA0, 0x80},       // U+D800 surrogate
		{0xC0, 0x80},             // overlong NUL
		{0xE0, 0x80, 0x80},       // overlong
		{0xF0, 0x80, 0x80, 0x80}, // overlong 4-byte
		{0xF4, 0x90, 0x80, 0x80}, // > U+10FFFF
		{0x80},                   // stray continuation
		{0xF5, 0x80, 0x80, 0x80}, // F5 illegal leader
	}
	for _, payload := range cases {
		fb := newFrameBuilder()
		h := &recordingHandler{}
		p := New(h, Config{})
		_, err := p.Write(fb.frame(true, OpText, payload, true))
		var ce *CloseError
		if !errors.As(err, &ce) || ce.Code != CloseUnsupportedData {
			t.Fatalf("payload %x: err = %v, want 1007", payload, err)
		}
		if h.ends != 0 {
			t.Fatalf("payload %x: message should not end", payload)
		}
	}
}

func TestRSVBitsRejectedWithoutExtension(t *testing.T) {
	fb := newFrameBuilder()
	for _, rsv := range []uint8{1, 2, 3, 4, 7} {
		h := &recordingHandler{}
		p := New(h, Config{ExtensionsNegotiated: false})
		_, err := p.Write(fb.rsvFrame(rsv, OpText, []byte("x")))
		var ce *CloseError
		if !errors.As(err, &ce) || ce.Code != CloseProtocolError {
			t.Fatalf("rsv %d: err = %v, want 1002", rsv, err)
		}
	}
	// With an extension negotiated, RSV1 is accepted.
	h := &recordingHandler{}
	p := New(h, Config{ExtensionsNegotiated: true})
	if err := feedErr(p, fb.rsvFrame(1, OpText, []byte("x"))); err != nil {
		t.Fatalf("negotiated extension rejected: %v", err)
	}
}

func feedErr(p *Parser, data []byte) error {
	_, err := p.Write(data)
	return err
}

func TestUndefinedOpcode(t *testing.T) {
	fb := newFrameBuilder()
	for _, op := range []Opcode{0x3, 0x7, 0xB, 0xF} {
		h := &recordingHandler{}
		p := New(h, Config{})
		_, err := p.Write(fb.frame(true, op, []byte("x"), true))
		var ce *CloseError
		if !errors.As(err, &ce) || ce.Code != CloseProtocolError {
			t.Fatalf("opcode %x: err = %v, want 1002", op, err)
		}
	}
}

func TestFragmentedControlFrameRejected(t *testing.T) {
	fb := newFrameBuilder()
	h := &recordingHandler{}
	p := New(h, Config{})
	// FIN=0 on a ping
	_, err := p.Write(fb.frame(false, OpPing, []byte("x"), true))
	var ce *CloseError
	if !errors.As(err, &ce) || ce.Code != CloseProtocolError {
		t.Fatalf("err = %v, want 1002", err)
	}
}

func TestControlFrameOversizeRejected(t *testing.T) {
	fb := newFrameBuilder()
	h := &recordingHandler{}
	p := New(h, Config{})
	_, err := p.Write(fb.frame(true, OpPing, make([]byte, 126), true))
	var ce *CloseError
	if !errors.As(err, &ce) || ce.Code != CloseProtocolError {
		t.Fatalf("err = %v, want 1002", err)
	}
}

func TestMessageSizeLimit(t *testing.T) {
	fb := newFrameBuilder()
	h := &recordingHandler{}
	p := New(h, Config{MaxMessageSize: 100})
	// Single frame over the limit -> 1009.
	_, err := p.Write(fb.frame(true, OpBinary, make([]byte, 101), true))
	var ce *CloseError
	if !errors.As(err, &ce) || ce.Code != CloseMessageTooLarge {
		t.Fatalf("single: err = %v, want 1009", err)
	}

	// Cumulative fragments over the limit.
	h2 := &recordingHandler{}
	p2 := New(h2, Config{MaxMessageSize: 100})
	var stream []byte
	stream = append(stream, fb.frame(false, OpBinary, make([]byte, 60), true)...)
	stream = append(stream, fb.frame(true, OpContinuation, make([]byte, 41), true)...)
	_, err = p2.Write(stream)
	if !errors.As(err, &ce) || ce.Code != CloseMessageTooLarge {
		t.Fatalf("fragmented: err = %v, want 1009", err)
	}
}

func TestNonMinimalLengthEncoding(t *testing.T) {
	fb := newFrameBuilder()
	// 100 bytes encoded with the 16-bit form.
	ext16 := make([]byte, 2)
	binary.BigEndian.PutUint16(ext16, 100)
	h := &recordingHandler{}
	p := New(h, Config{})
	_, err := p.Write(fb.rawLenFrame(OpText, make([]byte, 100), 126, ext16))
	var ce *CloseError
	if !errors.As(err, &ce) || ce.Code != CloseProtocolError {
		t.Fatalf("16-bit non-minimal: err = %v, want 1002", err)
	}

	// 100 bytes encoded with the 64-bit form.
	ext64 := make([]byte, 8)
	binary.BigEndian.PutUint64(ext64, 100)
	h2 := &recordingHandler{}
	p2 := New(h2, Config{})
	_, err = p2.Write(fb.rawLenFrame(OpText, make([]byte, 100), 127, ext64))
	if !errors.As(err, &ce) || ce.Code != CloseProtocolError {
		t.Fatalf("64-bit non-minimal: err = %v, want 1002", err)
	}
}

func TestLengthHighBitSetRejected(t *testing.T) {
	fb := newFrameBuilder()
	ext64 := make([]byte, 8)
	binary.BigEndian.PutUint64(ext64, 1<<63)
	h := &recordingHandler{}
	p := New(h, Config{})
	// Payload is empty here; the header itself must be rejected.
	_, err := p.Write(fb.rawLenFrame(OpBinary, nil, 127, ext64))
	var ce *CloseError
	if !errors.As(err, &ce) || ce.Code != CloseProtocolError {
		t.Fatalf("err = %v, want 1002", err)
	}
}

func TestLengthBoundaries(t *testing.T) {
	// Frames whose lengths sit exactly on the encoding boundaries must all
	// round-trip. 65536 needs the 64-bit form; 65535 and 126 use 16-bit;
	// 125 stays in the 7-bit form.
	for _, n := range []int{124, 125, 126, 65535, 65536} {
		fb := newFrameBuilder()
		h := &recordingHandler{}
		p := New(h, Config{MaxMessageSize: n + 1})
		payload := make([]byte, n)
		for i := range payload {
			payload[i] = byte(i)
		}
		// Feed through single-byte chunks to stress header accumulation.
		feed(t, p, fb.frame(true, OpBinary, payload, true), 1)
		if !bytes.Equal(h.data, payload) {
			t.Fatalf("length %d: payload mismatch (got %d bytes)", n, len(h.data))
		}
		if h.ends != 1 {
			t.Fatalf("length %d: ends = %d", n, h.ends)
		}
	}
}

func TestCloseFrameValidation(t *testing.T) {
	fb := newFrameBuilder()

	// Normal close with reason.
	h := &recordingHandler{}
	p := New(h, Config{})
	body := append([]byte{0x03, 0xE8}, []byte("bye")...) // 1000
	feed(t, p, fb.frame(true, OpClose, body, true), 1)
	if len(h.closes) != 1 || h.closes[0].code != CloseNormal || string(h.closes[0].reason) != "bye" {
		t.Fatalf("close event = %+v", h.closes)
	}
	if !p.Closed() {
		t.Fatal("parser should be closed")
	}

	// Invalid status code.
	h2 := &recordingHandler{}
	p2 := New(h2, Config{})
	bad := []byte{0x03, 0xE9} // 1001 is valid; pick 1004 (reserved)
	bad = []byte{0x03, 0xEC}  // 1004 reserved/unassigned
	_, err := p2.Write(fb.frame(true, OpClose, bad, true))
	var ce *CloseError
	if !errors.As(err, &ce) || ce.Code != CloseProtocolError {
		t.Fatalf("bad code: err = %v, want 1002", err)
	}

	// Invalid UTF-8 reason -> 1007.
	h3 := &recordingHandler{}
	p3 := New(h3, Config{})
	badReason := []byte{0x03, 0xE8, 0xFF}
	_, err = p3.Write(fb.frame(true, OpClose, badReason, true))
	if !errors.As(err, &ce) || ce.Code != CloseUnsupportedData {
		t.Fatalf("bad reason: err = %v, want 1007", err)
	}

	// One-byte body is illegal.
	h4 := &recordingHandler{}
	p4 := New(h4, Config{})
	_, err = p4.Write(fb.frame(true, OpClose, []byte{0x03}, true))
	if !errors.As(err, &ce) || ce.Code != CloseProtocolError {
		t.Fatalf("one-byte body: err = %v, want 1002", err)
	}

	// Empty body is legal and yields code zero.
	h5 := &recordingHandler{}
	p5 := New(h5, Config{})
	feed(t, p5, fb.frame(true, OpClose, nil, true), 1)
	if len(h5.closes) != 1 || h5.closes[0].code != 0 {
		t.Fatalf("empty close = %+v", h5.closes)
	}
}

func TestContinuationWithoutStart(t *testing.T) {
	fb := newFrameBuilder()
	h := &recordingHandler{}
	p := New(h, Config{})
	_, err := p.Write(fb.frame(true, OpContinuation, []byte("x"), true))
	var ce *CloseError
	if !errors.As(err, &ce) || ce.Code != CloseProtocolError {
		t.Fatalf("err = %v, want 1002", err)
	}
}

func TestNestedDataFrameRejected(t *testing.T) {
	fb := newFrameBuilder()
	h := &recordingHandler{}
	p := New(h, Config{})
	var stream []byte
	stream = append(stream, fb.frame(false, OpText, []byte("a"), true)...)
	stream = append(stream, fb.frame(true, OpText, []byte("b"), true)...)
	_, err := p.Write(stream)
	var ce *CloseError
	if !errors.As(err, &ce) || ce.Code != CloseProtocolError {
		t.Fatalf("err = %v, want 1002", err)
	}
}

func TestIncompleteMessageOnAbort(t *testing.T) {
	fb := newFrameBuilder()
	h := &recordingHandler{}
	p := New(h, Config{})
	p.Write(fb.frame(false, OpText, []byte("partial"), true))
	if !p.IncompleteMessage() {
		t.Fatal("expected incomplete message")
	}
	p.Abort()
	if p.IncompleteMessage() {
		t.Fatal("abort should clear incomplete state")
	}
}

func TestRandomizedStreamMatchesBufferedParse(t *testing.T) {
	// Build a stream of many frames, then compare parser output across many
	// random segmentations against a one-shot parse.
	fb := newFrameBuilder()
	var stream []byte
	msgs := []string{
		"short", "你好世界", strings.Repeat("abc123", 1000), "x",
		"😀emoji🎉", strings.Repeat("中", 3000),
	}
	for i, m := range msgs {
		// Split roughly every other message into fragments.
		if i%2 == 0 && len(m) > 4 {
			half := len(m) / 2
			stream = append(stream, fb.frame(false, OpText, []byte(m[:half]), true)...)
			// Control frames are never fragmented: the ping carries FIN.
			stream = append(stream, fb.frame(true, OpPing, []byte{byte(i)}, true)...)
			stream = append(stream, fb.frame(true, OpContinuation, []byte(m[half:]), true)...)
		} else {
			stream = append(stream, fb.frame(true, OpText, []byte(m), true)...)
		}
	}
	wantAll := strings.Join(msgs, "")

	// Reference: one-shot parse on a private copy (the parser unmaskes in
	// place and would otherwise leave stream mutated for the iterations).
	ref := &recordingHandler{}
	refP := New(ref, Config{})
	if _, err := refP.Write(append([]byte(nil), stream...)); err != nil {
		t.Fatal(err)
	}
	if string(ref.data) != wantAll {
		t.Fatalf("reference parse mismatch")
	}

	// Randomized segmentations. A dedicated RNG keeps segmentation choices
	// independent of the frame builder's key RNG, and every iteration parses
	// a fresh copy because the parser mutates its input in place.
	segRNG := rand.New(rand.NewSource(42))
	for iter := 0; iter < 20; iter++ {
		input := append([]byte(nil), stream...)
		h := &recordingHandler{}
		p := New(h, Config{})
		pos := 0
		for pos < len(input) {
			k := 1 + segRNG.Intn(512)
			if pos+k > len(input) {
				k = len(input) - pos
			}
			if _, err := p.Write(input[pos : pos+k]); err != nil {
				t.Fatalf("iter %d: %v", iter, err)
			}
			pos += k
		}
		if string(h.data) != wantAll {
			t.Fatalf("iter %d: data mismatch len %d vs %d", iter, len(h.data), len(wantAll))
		}
		if h.ends != ref.ends || len(h.pings) != len(ref.pings) {
			t.Fatalf("iter %d: event counts differ", iter)
		}
	}
}
