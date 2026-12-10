// Command demo drives the wsframe parser over a synthetic, aggressively
// fragmented WebSocket byte stream to show the access-service integration
// pattern: arbitrary chunk sizes, interleaved control frames, split UTF-8
// code points, and standard close codes.
package main

import (
	"fmt"
	"math/rand"
	"os"

	"wsframe"
)

// sink implements wsframe.EventHandler by printing events. In a real access
// service it would hand payloads to the transcription pipeline and answer
// pings on the write side.
type sink struct {
	n int
}

func (s *sink) OnMessageStart(op wsframe.Opcode) {
	kind := "text"
	if op == wsframe.OpBinary {
		kind = "binary"
	}
	fmt.Printf("  > message start (%s)\n", kind)
}

func (s *sink) OnMessagePayload(b []byte) {
	s.n += len(b)
}

func (s *sink) OnMessageEnd() {
	fmt.Printf("  < message end (%d payload bytes so far)\n", s.n)
}

func (s *sink) OnPing(b []byte) {
	fmt.Printf("  ! ping (%q) — answer immediately, do not wait on data\n", b)
}

func (s *sink) OnPong(b []byte) {
	fmt.Printf("  ! pong (%q)\n", b)
}

func (s *sink) OnClose(code wsframe.CloseCode, reason []byte) {
	fmt.Printf("  x close code=%d reason=%q\n", code, reason)
}

func main() {
	rng := rand.New(rand.NewSource(7))
	fb := newFrameBuilder(rng)

	var stream []byte
	// A fragmented text message whose CJK code point straddles fragments,
	// with a ping and pong interleaved between fragments.
	stream = append(stream, fb.frame(false, wsframe.OpText, []byte("Hel"), true)...)
	stream = append(stream, fb.frame(true, wsframe.OpPing, []byte("beat"), true)...)
	stream = append(stream, fb.frame(false, wsframe.OpContinuation, []byte("lo 你"), true)...)
	stream = append(stream, fb.frame(true, wsframe.OpPong, []byte("ack"), true)...)
	stream = append(stream, fb.frame(true, wsframe.OpContinuation, []byte("好 world"), true)...)
	// A clean close with a status code and reason.
	stream = append(stream, fb.close(wsframe.CloseNormal, []byte("bye"))...)

	h := &sink{}
	p := wsframe.New(h, wsframe.Config{})

	fmt.Printf("feeding %d wire bytes in random 1..16 byte chunks\n", len(stream))
	pos := 0
	for pos < len(stream) {
		k := 1 + rng.Intn(16)
		if pos+k > len(stream) {
			k = len(stream) - pos
		}
		if n, err := p.Write(stream[pos : pos+k]); err != nil {
			var ce *wsframe.CloseError
			if asClose(err, &ce) {
				fmt.Fprintf(os.Stderr, "connection close %d: %s\n", ce.Code, ce.Reason)
				os.Exit(1)
			}
			fmt.Fprintf(os.Stderr, "unexpected error: %v\n", err)
			os.Exit(1)
		} else if n != k {
			fmt.Fprintf(os.Stderr, "short write: %d of %d\n", n, k)
			os.Exit(1)
		}
		pos += k
	}
	fmt.Println("stream replayed cleanly")
}

func asClose(err error, target **wsframe.CloseError) bool {
	if ce, ok := err.(*wsframe.CloseError); ok {
		*target = ce
		return true
	}
	return false
}
