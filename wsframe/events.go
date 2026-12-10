package wsframe

// Opcode is a WebSocket frame opcode (RFC 6455 section 5.2).
type Opcode uint8

const (
	// OpContinuation continues an earlier data frame.
	OpContinuation Opcode = 0x0
	// OpText carries a text message whose payload must be valid UTF-8.
	OpText Opcode = 0x1
	// OpBinary carries a binary message with opaque bytes.
	OpBinary Opcode = 0x2
	// OpClose terminates the connection.
	OpClose Opcode = 0x8
	// OpPing requests a pong.
	OpPing Opcode = 0x9
	// OpPong answers a ping or is sent unidirectionally.
	OpPong Opcode = 0xA
)

// IsControl reports whether the opcode is a control opcode. Control frames
// carry at most 125 payload bytes and are never fragmented.
func (o Opcode) IsControl() bool {
	return o >= 0x8
}

// IsData reports whether the opcode starts a data message.
func (o Opcode) IsData() bool {
	return o == OpText || o == OpBinary
}

func (o Opcode) valid() bool {
	switch o {
	case OpContinuation, OpText, OpBinary, OpClose, OpPing, OpPong:
		return true
	default:
		return false
	}
}

// EventHandler receives the parser's output. Every method is called inline
// from [Parser.Write], so implementations must not retain the payload slice
// beyond the call; copy the bytes if they need to outlive it.
//
// A handler that returns an error stops parsing and makes [Parser.Write]
// return that error. The parser does not assign an RFC close code to such an
// application-level error; use a [*CloseError] when the error itself should
// carry one, as the session layer does for backpressure.
type EventHandler interface {
	// OnMessageStart marks the beginning of a new data message. opcode is
	// OpText or OpBinary. For fragmented messages it is reported once, on
	// the first frame.
	OnMessageStart(opcode Opcode)

	// OnMessagePayload delivers a run of already-unmasked payload bytes.
	// A single message may produce many calls as frames and network reads
	// arrive; for text messages every delivered prefix is valid UTF-8.
	OnMessagePayload(b []byte)

	// OnMessageEnd marks the successful end of the message.
	OnMessageEnd()

	// OnPing delivers a ping control payload (at most 125 bytes).
	OnPing(b []byte)

	// OnPong delivers a pong control payload (at most 125 bytes).
	OnPong(b []byte)

	// OnClose delivers a close frame with its parsed status code and
	// reason. A zero code means the peer sent an empty close body. The
	// reason, when present, has already been validated as UTF-8.
	OnClose(code CloseCode, reason []byte)
}
