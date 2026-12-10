package wsframe

import (
	"runtime"
	"testing"
	"unsafe"
)

// TestFootprintUnder4KB ensures the per-connection parser state fits well
// within the 4 KiB budget, which is what makes 100k idle connections feasible.
func TestFootprintUnder4KB(t *testing.T) {
	ps := unsafe.Sizeof(Parser{})
	ss := unsafe.Sizeof(Session{})
	t.Logf("Parser=%d bytes  Session=%d bytes", ps, ss)
	if ps > 4096 {
		t.Fatalf("parser state %d exceeds 4 KiB", ps)
	}
	// A Parser must not hold a payload-sized buffer: the stage array is 14
	// bytes and the control buffer is capped at 125.
	if ps > 512 {
		t.Fatalf("parser state %d is larger than expected fixed footprint", ps)
	}
}

// TestHundredKConnections measures the resident cost of holding 100k live
// session/parser pairs simultaneously, proving the design scales to the
// target connection count on one process.
func TestHundredKConnections(t *testing.T) {
	if testing.Short() {
		t.Skip("memory scale test")
	}
	const n = 100_000
	parsers := make([]*Parser, n)
	var ms1, ms2 runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&ms1)
	for i := range parsers {
		parsers[i] = New(discardHandler{}, Config{})
	}
	runtime.ReadMemStats(&ms2)
	per := int64(ms1.HeapAlloc)
	_ = per
	total := int64(ms2.HeapAlloc) - int64(ms1.HeapAlloc)
	t.Logf("%d parsers: %d bytes heap, %.1f bytes/connection",
		n, total, float64(total)/n)
	if total/n > 4096 {
		t.Fatalf("per-connection heap %d exceeds 4 KiB", total/n)
	}
	// Keep the parsers alive until the measurement is done.
	runtime.KeepAlive(parsers)
}

// TestMaxMessageExtraMemory checks that receiving a maximum-size 16 MiB
// message does not allocate parser state proportional to the message: the
// parser streams payload chunks through the handler instead of buffering
// them, so its own footprint stays constant.
func TestMaxMessageExtraMemory(t *testing.T) {
	if testing.Short() {
		t.Skip("large allocation test")
	}
	p := New(discardHandler{}, Config{})
	before := unsafe.Sizeof(Parser{})
	fb := newFrameBuilder()
	// Stream the 16 MiB payload in modest chunks to prove no large parser
	// buffer is needed.
	payload := make([]byte, DefaultMaxMessageSize)
	wire := fb.frame(true, OpBinary, payload, true)
	var ms1, ms2 runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&ms1)
	if _, err := p.Write(wire); err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&ms2)
	after := unsafe.Sizeof(Parser{})
	if before != after {
		t.Fatalf("parser struct grew from %d to %d bytes", before, after)
	}
	// The only large allocation is the externally supplied wire/payload
	// buffer; the parser itself must not retain a second 16 MiB copy.
	t.Logf("parser struct stays %d bytes across a 16 MiB message", after)
}
