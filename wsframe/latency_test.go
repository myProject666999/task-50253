package wsframe

import (
	"bytes"
	"sort"
	"testing"
	"time"
)

// latencyHandler records the time between feeding a complete control frame
// and its event being raised.
type latencyHandler struct {
	discardHandler
	start    time.Time
	pingDur  []time.Duration
	firstPay time.Duration
	paid     bool
}

func (h *latencyHandler) OnPing([]byte) {
	h.pingDur = append(h.pingDur, time.Since(h.start))
}

func (h *latencyHandler) OnMessagePayload([]byte) {
	if !h.paid {
		h.firstPay = time.Since(h.start)
		h.paid = true
	}
}

// TestControlFrameLatency verifies a control frame interleaved between
// fragments of a large unfinished message is reported immediately rather than
// waiting for the message to complete. Bounds are generous for a shared CI
// host while still demonstrating sub-100-microsecond delivery.
func TestControlFrameLatency(t *testing.T) {
	if testing.Short() {
		t.Skip("timing test")
	}
	fb := newFrameBuilder()
	big := bytes.Repeat([]byte("x"), 1<<18)
	h := &latencyHandler{}
	p := New(h, Config{})

	// First fragment of a large message, deliberately not finished.
	head := fb.frame(false, OpBinary, big, true)
	if _, err := p.Write(head); err != nil {
		t.Fatal(err)
	}

	// Now a ping; its whole frame is fed at once.
	ping := fb.frame(true, OpPing, []byte("n"), true)
	const samples = 200
	for i := 0; i < samples; i++ {
		// Re-arm a fresh ping each iteration by feeding into a parser whose
		// message stays open; pings remain independent events.
		h.start = time.Now()
		if _, err := p.Write(ping); err != nil {
			t.Fatal(err)
		}
	}
	if len(h.pingDur) != samples {
		t.Fatalf("got %d pings, want %d", len(h.pingDur), samples)
	}
	sort.Slice(h.pingDur, func(i, j int) bool { return h.pingDur[i] < h.pingDur[j] })
	p99 := h.pingDur[int(float64(samples)*0.99)]
	t.Logf("ping delivery p50=%v p99=%v max=%v",
		h.pingDur[samples/2], p99, h.pingDur[samples-1])
	if p99 > 100*time.Microsecond {
		t.Fatalf("ping p99 %v exceeds 100us budget", p99)
	}
}

// TestFirstPayloadLatency measures how quickly the first bytes of a large
// message become available after their network chunk arrives.
func TestFirstPayloadLatency(t *testing.T) {
	if testing.Short() {
		t.Skip("timing test")
	}
	fb := newFrameBuilder()
	// Build a 16 MiB message frame but feed only its header plus first 1 KiB.
	payload := make([]byte, DefaultMaxMessageSize)
	wire := fb.frame(true, OpBinary, payload, true)
	headerLen := len(wire) - len(payload)

	h := &latencyHandler{}
	p := New(h, Config{})
	if _, err := p.Write(wire[:headerLen]); err != nil {
		t.Fatal(err)
	}
	const samples = 200
	var durs []time.Duration
	for i := 0; i < samples; i++ {
		h.paid = false
		// Fresh parser each iteration to re-observe the first payload.
		pp := New(h, Config{})
		pp.Write(wire[:headerLen])
		chunk := wire[headerLen : headerLen+1024]
		h.start = time.Now()
		if _, err := pp.Write(chunk); err != nil {
			t.Fatal(err)
		}
		durs = append(durs, h.firstPay)
	}
	sort.Slice(durs, func(i, j int) bool { return durs[i] < durs[j] })
	p99 := durs[int(float64(samples)*0.99)]
	t.Logf("first-payload p50=%v p99=%v", durs[samples/2], p99)
	if p99 > 500*time.Microsecond {
		t.Fatalf("first payload p99 %v exceeds budget", p99)
	}
}
