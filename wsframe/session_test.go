package wsframe

import (
	"bytes"
	"testing"
	"time"
)

func TestSessionMessageRoundTrip(t *testing.T) {
	fb := newFrameBuilder()
	s := NewSession(SessionConfig{})
	msg := []byte("hello 世界")
	if _, err := s.Feed(fb.frame(true, OpText, msg, true)); err != nil {
		t.Fatal(err)
	}
	got, ok := s.Next()
	if !ok || got.Opcode != OpText || !bytes.Equal(got.Data, msg) {
		t.Fatalf("got %+v ok=%v", got, ok)
	}
}

func TestSessionControlPrompt(t *testing.T) {
	fb := newFrameBuilder()
	s := NewSession(SessionConfig{})
	var stream []byte
	stream = append(stream, fb.frame(false, OpBinary, make([]byte, 1<<16), true)...)
	stream = append(stream, fb.frame(true, OpPing, []byte("hb"), true)...)
	stream = append(stream, fb.frame(true, OpContinuation, make([]byte, 16), true)...)
	if _, err := s.Feed(stream); err != nil {
		t.Fatal(err)
	}
	// The ping must be visible even though it is consumed non-blocking.
	ce, ok := s.NextControl()
	if !ok || ce.Kind != OpPing || string(ce.Payload) != "hb" {
		t.Fatalf("control = %+v ok=%v", ce, ok)
	}
	if _, ok := s.Next(); !ok {
		t.Fatal("data message should still be deliverable after the ping")
	}
}

func TestSessionBackpressureCloses1008(t *testing.T) {
	fb := newFrameBuilder()
	// Cap backlog at 1 KiB; send messages without consuming.
	s := NewSession(SessionConfig{
		Parser:     Config{MaxMessageSize: 4096},
		MaxBacklog: 1024,
	})
	var stream []byte
	for i := 0; i < 8; i++ {
		stream = append(stream, fb.frame(true, OpBinary, make([]byte, 256), true)...)
	}
	_, err := s.Feed(stream)
	var ce *CloseError
	if !asClose(err, &ce) || ce.Code != ClosePolicyViolation {
		t.Fatalf("err = %v, want 1008", err)
	}
	if !s.Closed() {
		t.Fatal("session should be closed")
	}
}

func TestSlowConnectionIsolation(t *testing.T) {
	// One slow session backs up; a separate session on the same process must
	// keep delivering without being affected by the slow one's backlog.
	fb := newFrameBuilder()
	slow := NewSession(SessionConfig{MaxBacklog: 512})
	fast := NewSession(SessionConfig{})

	// Flood the slow one until it closes.
	for i := 0; i < 64 && !slow.Closed(); i++ {
		slow.Feed(fb.frame(true, OpBinary, make([]byte, 128), true))
	}
	if !slow.Closed() {
		t.Fatal("slow session should have hit its backlog cap")
	}
	// The fast session still accepts and delivers every message. It stays
	// open, so consume exactly the number queued rather than blocking on a
	// further Next().
	for i := 0; i < 100; i++ {
		if _, err := fast.Feed(fb.frame(true, OpText, []byte("ok"), true)); err != nil {
			t.Fatalf("fast session affected at %d: %v", i, err)
		}
	}
	delivered := 0
	for i := 0; i < 100; i++ {
		if _, ok := fast.Next(); !ok {
			t.Fatalf("fast session closed early after %d messages", delivered)
		}
		delivered++
	}
	if delivered != 100 {
		t.Fatalf("fast delivered %d, want 100", delivered)
	}
	if fast.Backlog() != 0 {
		t.Fatalf("fast backlog = %d, want 0", fast.Backlog())
	}
}

func TestSessionAbnormalDisconnect(t *testing.T) {
	fb := newFrameBuilder()
	s := NewSession(SessionConfig{})
	// One complete message, then a fragment that never finishes.
	s.Feed(fb.frame(true, OpText, []byte("complete"), true))
	s.Feed(fb.frame(false, OpText, []byte("partial"), true))
	s.MarkDisconnected()

	if !s.Incomplete() {
		t.Fatal("in-flight message must be flagged incomplete")
	}
	// The fully received message remains valid and retrievable.
	msg, ok := s.Next()
	if !ok || string(msg.Data) != "complete" {
		t.Fatalf("complete message lost: %+v ok=%v", msg, ok)
	}
	if _, ok := s.Next(); ok {
		t.Fatal("no further messages after disconnect")
	}
}

func TestSessionPoolRecycles(t *testing.T) {
	pool := NewSessionPool(SessionConfig{MaxBacklog: 2048})
	s1 := pool.Get()
	fb := newFrameBuilder()
	s1.Feed(fb.frame(true, OpText, []byte("first"), true))
	if _, ok := s1.Next(); !ok {
		t.Fatal("message before recycle")
	}
	pool.Put(s1)

	s2 := pool.Get()
	if s2.Closed() || s2.Incomplete() || s2.Backlog() != 0 {
		t.Fatal("recycled session did not reset")
	}
	// The recycled parser must accept a fresh connection cleanly.
	if _, err := s2.Feed(fb.frame(true, OpText, []byte("second"), true)); err != nil {
		t.Fatalf("recycled parser rejected valid frame: %v", err)
	}
	msg, ok := s2.Next()
	if !ok || string(msg.Data) != "second" {
		t.Fatalf("recycled session message = %+v ok=%v", msg, ok)
	}
}

func TestSessionCloseErrorPropagation(t *testing.T) {
	fb := newFrameBuilder()
	s := NewSession(SessionConfig{})
	// Invalid UTF-8 -> 1007 surfaced through Feed and CloseError.
	_, err := s.Feed(fb.frame(true, OpText, []byte{'a', 0xFF}, true))
	var ce *CloseError
	if !asClose(err, &ce) || ce.Code != CloseUnsupportedData {
		t.Fatalf("err = %v, want 1007", err)
	}
	if got := s.CloseError(); got == nil || got.Code != CloseUnsupportedData {
		t.Fatalf("CloseError = %v", got)
	}
}

func TestSessionNextBlocksAndUnblocks(t *testing.T) {
	s := NewSession(SessionConfig{})
	done := make(chan Message, 1)
	go func() {
		m, _ := s.Next()
		done <- m
	}()
	time.Sleep(20 * time.Millisecond)
	fb := newFrameBuilder()
	s.Feed(fb.frame(true, OpText, []byte("wake"), true))
	select {
	case m := <-done:
		if string(m.Data) != "wake" {
			t.Fatalf("got %q", m.Data)
		}
	case <-time.After(time.Second):
		t.Fatal("Next did not unblock on message")
	}
}
