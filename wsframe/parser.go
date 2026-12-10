package wsframe

import "unsafe"

// DefaultMaxMessageSize is the cap applied when [Config.MaxMessageSize] is
// left zero: 16 MiB.
const DefaultMaxMessageSize = 16 << 20

// Config configures a [Parser].
type Config struct {
	// MaxMessageSize bounds the total payload size of one reassembled
	// message across all of its fragments. Zero means DefaultMaxMessageSize.
	MaxMessageSize int

	// ExtensionsNegotiated must be true if the opening handshake negotiated
	// an extension that uses the RSV1-3 bits. When false any non-zero RSV
	// bit is a protocol error.
	ExtensionsNegotiated bool
}

// frame parsing phases.
const (
	phaseHeader  = iota // accumulating the fixed header + extended length + mask
	phasePayload        // draining a frame payload
)

// Parser turns an inbound RFC 6455 byte stream into message and control
// events. It is a single-connection state machine: create one per connection
// and feed every read from that connection to [Parser.Write].
//
// The zero Parser is not ready; use [New]. A Parser is not safe for concurrent
// use, mirroring the single-goroutine ownership model of one TCP connection.
type Parser struct {
	h   EventHandler
	cfg Config

	phase  uint8
	closed bool
	failed bool

	// Header accumulation. A frame header is at most 14 bytes; stage holds
	// the partial bytes and headLen is the total header length learned once
	// the first two bytes have been parsed.
	stage    [14]byte
	stageN   int
	headLen  int
	gotFirst bool

	// Decoded metadata for the frame whose payload is being drained.
	fin        bool
	rsv        uint8
	opcode     Opcode
	maskKey    uint32
	frameLen   int64
	payloadOff int64 // payload bytes consumed within the current frame

	// Reassembly state for the message in flight.
	msgActive bool
	msgOpcode Opcode
	msgSize   int64 // total payload delivered to the current message
	utf       utf8State

	// controlBuf holds the at-most-125-byte payload of the control frame
	// currently being drained. It is reused across frames and never grows
	// beyond the control-frame limit.
	controlBuf [125]byte
	controlN   int
}

// New creates a Parser that reports events to h.
func New(h EventHandler, cfg Config) *Parser {
	if cfg.MaxMessageSize <= 0 {
		cfg.MaxMessageSize = DefaultMaxMessageSize
	}
	return &Parser{h: h, cfg: cfg}
}

// Reset returns the parser to its initial state without reallocating, so a
// Parser can be returned to a sync.Pool when a connection closes.
func (p *Parser) Reset(h EventHandler, cfg Config) {
	if cfg.MaxMessageSize <= 0 {
		cfg.MaxMessageSize = DefaultMaxMessageSize
	}
	*p = Parser{h: h, cfg: cfg}
}

// Closed reports whether a close frame has been processed or a fatal
// violation has been encountered.
func (p *Parser) Closed() bool { return p.closed || p.failed }

// Write consumes bytes from a single connection's read. b may contain any
// number of partial or complete frames, control frames interleaved between
// fragments, and bytes belonging to multiple messages. It returns the number
// of bytes consumed, which is always len(b) unless a handler returned an
// error. On a protocol violation the returned error is a [*CloseError]
// carrying the RFC 6455 status code the access service must send back.
func (p *Parser) Write(b []byte) (int, error) {
	if p.failed || p.closed {
		// Once a close has been processed, further inbound bytes are
		// ignored rather than producing duplicate events.
		return len(b), nil
	}
	consumed := 0
	for len(b) > 0 {
		if p.phase == phaseHeader {
			// First gather the two fixed bytes, then extend the target as
			// the extended-length and mask fields become known.
			for p.stageN < 2 && len(b) > 0 {
				p.stage[p.stageN] = b[0]
				p.stageN++
				b = b[1:]
				consumed++
			}
			if p.stageN < 2 {
				break
			}
			target := p.headerTarget()
			for p.stageN < target && len(b) > 0 {
				p.stage[p.stageN] = b[0]
				p.stageN++
				b = b[1:]
				consumed++
			}
			if p.stageN < target {
				break
			}
			if err := p.beginFrame(); err != nil {
				p.failed = true
				return consumed, err
			}
			if p.frameLen == 0 {
				if err := p.finishEmptyFrame(); err != nil {
					p.failed = true
					return consumed, err
				}
				continue
			}
		}
		// phasePayload
		take := int(p.frameLen - p.payloadOff)
		if take > len(b) {
			take = len(b)
		}
		chunk := b[:take]
		if err := p.consumePayload(chunk); err != nil {
			p.failed = true
			return consumed + take, err
		}
		b = b[take:]
		consumed += take
		if p.payloadOff == p.frameLen {
			if err := p.endFrame(); err != nil {
				p.failed = true
				return consumed, err
			}
		}
	}
	return consumed, nil
}

// headerTarget reports the total on-wire header length from the second byte.
// It is only called once the two fixed bytes have been accumulated.
func (p *Parser) headerTarget() int {
	rawLen := p.stage[1] & 0x7F
	masked := p.stage[1]&0x80 != 0
	base := 2
	switch {
	case rawLen == 126:
		base = 4
	case rawLen == 127:
		base = 10
	}
	if masked {
		base += 4
	}
	return base
}

// beginFrame decodes the fully accumulated header and validates everything
// that can be checked before the payload.
func (p *Parser) beginFrame() error {
	p.gotFirst = true
	b0 := p.stage[0]
	b1 := p.stage[1]
	p.fin = b0&0x80 != 0
	p.rsv = (b0 >> 4) & 0x07
	p.opcode = Opcode(b0 & 0x0F)

	masked := b1&0x80 != 0
	rawLen := int64(b1 & 0x7F)

	// Determine the total header length and decode the extended length.
	var payloadLen int64
	switch {
	case rawLen < 126:
		payloadLen = rawLen
		p.headLen = 2
	case rawLen == 126:
		p.headLen = 4
		if p.stageN < 4 {
			// headerNeeded drives more reads; unreachable when called full.
			return nil
		}
		payloadLen = int64(uint16(p.stage[2])<<8 | uint16(p.stage[3]))
		// A length that fits in 7 bits must not use the 16-bit encoding.
		if payloadLen <= 125 {
			return protocolError("non-minimal length encoding: %d sent as 16-bit", payloadLen)
		}
	case rawLen == 127:
		p.headLen = 10
		if p.stageN < 10 {
			return nil
		}
		hi := uint64(p.stage[2])<<56 | uint64(p.stage[3])<<48 |
			uint64(p.stage[4])<<40 | uint64(p.stage[5])<<32 |
			uint64(p.stage[6])<<24 | uint64(p.stage[7])<<16 |
			uint64(p.stage[8])<<8 | uint64(p.stage[9])
		// The high bit of the 64-bit length is reserved and must be zero.
		if hi&(1<<63) != 0 {
			return protocolError("64-bit payload length has the most significant bit set")
		}
		payloadLen = int64(hi)
		// A length that fits in 16 bits must not use the 64-bit encoding.
		if payloadLen <= 65535 {
			return protocolError("non-minimal length encoding: %d sent as 64-bit", payloadLen)
		}
	}
	// RSV bits are only legal when an extension defining them was negotiated.
	if p.rsv != 0 && !p.cfg.ExtensionsNegotiated {
		return protocolError("RSV bits set (%d) without a negotiated extension", p.rsv)
	}
	if !p.opcode.valid() {
		return protocolError("undefined opcode 0x%x", uint8(p.opcode))
	}

	isControl := p.opcode.IsControl()
	if isControl {
		if !p.fin {
			return protocolError("control frame (opcode 0x%x) is fragmented", uint8(p.opcode))
		}
		if payloadLen > 125 {
			return protocolError("control frame payload of %d bytes exceeds 125", payloadLen)
		}
	}

	// Fragmentation ordering: a non-continuation data frame may only start
	// when no message is in flight; continuation requires one.
	if p.opcode == OpContinuation {
		if !p.msgActive {
			return protocolError("continuation frame without a started message")
		}
	} else if p.opcode.IsData() {
		if p.msgActive {
			return protocolError("new data frame (opcode 0x%x) before the previous message finished", uint8(p.opcode))
		}
	}

	// Masking is mandatory for every client-to-server frame.
	if !masked {
		// RFC 6455 5.1: a server receiving an unmasked client frame fails
		// the connection with status 1002.
		return protocolError("client frame is not masked")
	}
	// The key sits immediately after the length field; capture its offset
	// before headLen is extended to include the four key bytes.
	moff := p.headLen
	p.maskKey = uint32(p.stage[moff])<<24 | uint32(p.stage[moff+1])<<16 |
		uint32(p.stage[moff+2])<<8 | uint32(p.stage[moff+3])
	p.headLen += 4

	// Message size accounting across fragments.
	if p.opcode.IsData() || p.opcode == OpContinuation {
		if p.msgSize+payloadLen > int64(p.cfg.MaxMessageSize) {
			return sizeError("message would exceed %d bytes", p.cfg.MaxMessageSize)
		}
	}

	p.frameLen = payloadLen
	p.payloadOff = 0
	p.phase = phasePayload
	return nil
}

// consumePayload unmaskes and dispatches one network chunk of the current
// frame's payload.
func (p *Parser) consumePayload(chunk []byte) error {
	off := int(p.payloadOff)
	// Unmask in place. chunk aliases the caller's read buffer, which the
	// parser owns for the duration of this call; events are emitted before
	// Write returns.
	unmask(chunk, p.maskKey, off)
	p.payloadOff += int64(len(chunk))

	switch p.opcode {
	case OpPing, OpPong, OpClose:
		// Control frames are not fragmented and hold at most 125 bytes, but
		// their bytes can still be split across network reads. Accumulate
		// into the fixed control buffer and emit once the frame completes.
		n := copy(p.controlBuf[p.controlN:], chunk)
		p.controlN += n
		return nil
	default:
		return p.deliverData(chunk)
	}
}

// deliverData feeds a data-frame chunk into the reassembled message,
// validating text payloads as a continuous UTF-8 stream across fragments and
// network reads.
func (p *Parser) deliverData(chunk []byte) error {
	if !p.msgActive {
		// First frame of a new message.
		p.msgActive = true
		p.msgOpcode = p.opcode
		p.msgSize = 0
		p.utf.reset()
		p.h.OnMessageStart(p.opcode)
	}
	p.msgSize += int64(len(chunk))

	if p.msgOpcode == OpText {
		// Locate the first invalid byte, if any, delivering the valid
		// prefix first so previously delivered content is not revoked.
		idx := p.utf.validateFast(chunk)
		if idx >= 0 {
			if idx > 0 {
				p.h.OnMessagePayload(chunk[:idx])
			}
			return dataError("invalid UTF-8 in text message at byte offset %d", p.msgSize-int64(len(chunk))+int64(idx))
		}
		// A code point may straddle the chunk boundary; that is legal and
		// the validator carries the partial state into the next call.
	}
	p.h.OnMessagePayload(chunk)
	return nil
}

// endFrame runs once all payload bytes of a frame have been consumed.
func (p *Parser) endFrame() error {
	var err error
	body := p.controlBuf[:p.controlN]
	switch p.opcode {
	case OpPing:
		p.h.OnPing(body)
	case OpPong:
		p.h.OnPong(body)
	case OpClose:
		err = p.emitClose(body)
	default:
		err = p.finishDataFrame()
	}
	p.controlN = 0
	p.phase = phaseHeader
	p.stageN = 0
	p.gotFirst = false
	p.headLen = 0
	return err
}

// finishEmptyFrame handles a zero-length frame without entering the payload
// phase, keeping empty pings, empty close frames and empty data frames on the
// same path as normal ones.
func (p *Parser) finishEmptyFrame() error {
	p.controlN = 0
	return p.endFrame()
}

func (p *Parser) finishDataFrame() error {
	if !p.fin {
		// More fragments expected; keep message and UTF-8 state alive.
		return nil
	}
	if p.msgOpcode == OpText && p.utf.need != 0 {
		return dataError("text message ended in the middle of a UTF-8 sequence")
	}
	p.h.OnMessageEnd()
	p.msgActive = false
	p.msgOpcode = 0
	p.msgSize = 0
	p.utf.reset()
	return nil
}

// emitClose validates and reports a close frame. body is the fully
// accumulated, already-unmasked close payload.
func (p *Parser) emitClose(body []byte) error {
	var code CloseCode
	var reason []byte
	if len(body) >= 2 {
		code = CloseCode(uint16(body[0])<<8 | uint16(body[1]))
		if !validCloseCode(code) {
			return protocolError("close frame carries invalid status code %d", code)
		}
		reason = body[2:]
		var v utf8State
		if idx := v.validateFast(reason); idx >= 0 || v.need != 0 {
			// RFC 6455 5.5.1: an invalid UTF-8 close reason is 1007.
			return dataError("close reason is not valid UTF-8")
		}
	} else if len(body) == 1 {
		// A body of exactly one byte is never legal.
		return protocolError("close frame body has a truncated status code")
	}
	p.closed = true
	p.h.OnClose(code, reason)
	return nil
}

// validCloseCode implements RFC 6455 7.4.1: codes 1000-1011, 3000-3999 and
// 4000-4999 are legal on the wire; the unassigned 1xxx codes and anything
// outside those ranges are not.
func validCloseCode(c CloseCode) bool {
	switch c {
	case CloseNormal, CloseGoingAway, CloseProtocolError, CloseUnsupportedData,
		ClosePolicyViolation, CloseMessageTooLarge, CloseMandatoryExtension, CloseInternalError:
		return true
	}
	return c >= 3000 && c <= 4999
}

// Abort marks the connection torn down without a clean close frame. Any
// message whose final fragment had not arrived is reported as incomplete by
// the session layer; the parser itself simply discards the in-flight state.
func (p *Parser) Abort() {
	p.closed = true
	p.msgActive = false
	p.msgOpcode = 0
	p.msgSize = 0
	p.utf.reset()
}

// fail puts the parser into its terminal error state so subsequent Write
// calls stop producing events. It is used when an outer layer, such as the
// session backpressure guard, decides the connection must close.
func (p *Parser) fail() {
	p.failed = true
}

// IncompleteMessage reports whether a message is partially assembled when the
// connection stops delivering bytes.
func (p *Parser) IncompleteMessage() bool {
	return p.msgActive
}

var _ = unsafe.Sizeof(Parser{})
