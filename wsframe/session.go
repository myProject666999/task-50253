package wsframe

import "sync"

// SessionConfig configures a [Session].
type SessionConfig struct {
	// Parser configures the underlying RFC 6455 parser.
	Parser Config

	// MaxBacklog bounds the reassembled-but-unconsumed payload bytes queued
	// for one connection. When a message would push the backlog over this
	// cap the session closes that connection with status 1008. Zero means
	// one megabyte.
	MaxBacklog int

	// MaxBufferedMessage bounds the largest single message the session will
	// buffer whole. It defaults to the parser's MaxMessageSize; leave zero
	// to inherit it.
	MaxBufferedMessage int
}

// Message is one reassembled WebSocket data message.
type Message struct {
	// Opcode is OpText or OpBinary.
	Opcode Opcode
	// Data is the fully reassembled, unmasked payload. The slice is owned
	// by the receiver after Next returns and may be retained.
	Data []byte
}

// ControlEvent is a ping, pong, or close observed on a connection. Control
// frames are delivered ahead of any data message they were interleaved with.
type ControlEvent struct {
	Kind    Opcode // OpPing, OpPong, or OpClose
	Code    CloseCode
	Reason  []byte
	Payload []byte // ping/pong application data
}

// Session is the per-connection facade the access service drives. It owns a
// [Parser], reassembles messages into bounded buffers, enforces backpressure
// independently per connection, and records whether the connection ended with
// a message still in flight.
//
// A Session follows the same single-owner concurrency model as the parser:
// the connection's read goroutine calls [Feed], while the consumer goroutine
// calls [Next]. Those two methods are safe to call concurrently with each
// other; multiple Feeders or multiple consumers are not supported.
type Session struct {
	parser *Parser
	cfg    SessionConfig

	mu       sync.Mutex
	cond     *sync.Cond
	queue    []Message
	controls []ControlEvent
	backlog  int

	closed   bool
	closeErr *CloseError
	// backpressureErr is set once when the backlog cap is breached so the
	// triggering Feed call can return the 1008 status.
	backpressureErr *CloseError
	// incomplete is true when the transport stopped while a data message had
	// not received its final fragment.
	incomplete bool

	// pooled buffers reused across messages to keep allocation bounded.
	buf           []byte
	pendingOpcode Opcode
}

// NewSession creates a session.
func NewSession(cfg SessionConfig) *Session {
	if cfg.Parser.MaxMessageSize <= 0 {
		cfg.Parser.MaxMessageSize = DefaultMaxMessageSize
	}
	if cfg.MaxBacklog <= 0 {
		cfg.MaxBacklog = 1 << 20
	}
	if cfg.MaxBufferedMessage <= 0 {
		cfg.MaxBufferedMessage = cfg.Parser.MaxMessageSize
	}
	s := &Session{cfg: cfg}
	s.cond = sync.NewCond(&s.mu)
	s.parser = New(&sessionHandler{s: s}, cfg.Parser)
	return s
}

// Feed hands one transport read to the parser. It returns the number of bytes
// consumed and any close error. A non-nil [*CloseError] means the connection
// must be terminated with that status; the session is marked closed and
// [Next] will drain any already-queued messages first.
func (s *Session) Feed(b []byte) (int, error) {
	n, err := s.parser.Write(b)
	if err == nil {
		// A backpressure breach is raised asynchronously from the payload
		// handler; surface it as the result of this Write.
		s.mu.Lock()
		bpErr := s.backpressureErr
		s.mu.Unlock()
		if bpErr != nil {
			err = bpErr
		}
	}
	if err != nil {
		var ce *CloseError
		if asClose(err, &ce) {
			s.markClosed(ce, s.parser.IncompleteMessage())
		} else {
			s.markClosed(&CloseError{Code: CloseInternalError, Reason: err.Error()}, s.parser.IncompleteMessage())
		}
		s.cond.Broadcast()
	}
	return n, err
}

// MarkDisconnected records an abnormal transport teardown (TCP reset, read
// error) rather than a WebSocket close frame. Already fully received messages
// stay valid and remain retrievable via [Next]; a message whose final
// fragment never arrived is flagged as incomplete.
func (s *Session) MarkDisconnected() {
	s.mu.Lock()
	s.incomplete = s.parser.IncompleteMessage()
	if !s.closed {
		s.closed = true
	}
	s.parser.Abort()
	s.cond.Broadcast()
	s.mu.Unlock()
}

// Next blocks until a complete message is available, the session closes, or
// the session shuts down. On return ok is false when no more messages will be
// produced; any messages queued before closure are returned first.
func (s *Session) Next() (msg Message, ok bool) {
	s.mu.Lock()
	for len(s.queue) == 0 && !s.closed {
		s.cond.Wait()
	}
	if len(s.queue) == 0 {
		// Closed with nothing left queued: no further messages are coming.
		s.mu.Unlock()
		return Message{}, false
	}
	msg = s.queue[0]
	s.queue = s.queue[1:]
	s.backlog -= len(msg.Data)
	s.mu.Unlock()
	return msg, true
}

// NextControl returns a queued control event without blocking, if any.
// Control events are surfaced promptly so a ping interleaved between the
// fragments of a large message is answerable before that message completes.
func (s *Session) NextControl() (ControlEvent, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.controls) == 0 {
		return ControlEvent{}, false
	}
	c := s.controls[0]
	s.controls = s.controls[1:]
	return c, true
}

// CloseError returns the close status that terminated the session, or nil if
// the session is still open.
func (s *Session) CloseError() *CloseError {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closeErr
}

// Incomplete reports whether the connection ended with a partially assembled
// message. Fully received messages are never marked incomplete.
func (s *Session) Incomplete() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.incomplete
}

// Backlog reports the current queued payload bytes awaiting the consumer.
func (s *Session) Backlog() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.backlog
}

// Closed reports whether the session has terminated.
func (s *Session) Closed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *Session) markClosed(ce *CloseError, incomplete bool) {
	s.mu.Lock()
	s.closed = true
	s.closeErr = ce
	s.incomplete = incomplete
	s.cond.Broadcast()
	s.mu.Unlock()
}

// sessionHandler bridges parser events into the session's bounded queue.
type sessionHandler struct {
	s *Session
}

func (h *sessionHandler) OnMessageStart(opcode Opcode) {
	s := h.s
	s.mu.Lock()
	s.buf = s.buf[:0]
	s.pendingOpcode = opcode
	s.mu.Unlock()
}

func (h *sessionHandler) OnMessagePayload(b []byte) {
	s := h.s
	s.mu.Lock()
	// Enforce the per-connection backlog cap before the bytes are admitted.
	// A single message is itself bounded by the parser's MaxMessageSize, but
	// several queued messages can accumulate behind a slow consumer.
	if s.backpressureErr == nil && s.backlog+len(s.buf)+len(b) > s.cfg.MaxBacklog {
		s.backpressureErr = &CloseError{Code: ClosePolicyViolation, Reason: "per-connection backlog exceeded"}
		s.closed = true
		s.incomplete = s.parser.IncompleteMessage()
		s.cond.Broadcast()
		s.mu.Unlock()
		// Stop the parser from delivering further events on this connection.
		s.parser.fail()
		return
	}
	s.buf = append(s.buf, b...)
	s.mu.Unlock()
}

func (h *sessionHandler) OnMessageEnd() {
	s := h.s
	s.mu.Lock()
	data := make([]byte, len(s.buf))
	copy(data, s.buf)
	msg := Message{Opcode: s.pendingOpcode, Data: data}
	s.queue = append(s.queue, msg)
	s.backlog += len(data)
	s.buf = s.buf[:0]
	s.cond.Broadcast()
	s.mu.Unlock()
}

func (h *sessionHandler) OnPing(b []byte) {
	s := h.s
	s.mu.Lock()
	s.controls = append(s.controls, ControlEvent{Kind: OpPing, Payload: clone(b)})
	s.cond.Broadcast()
	s.mu.Unlock()
}

func (h *sessionHandler) OnPong(b []byte) {
	s := h.s
	s.mu.Lock()
	s.controls = append(s.controls, ControlEvent{Kind: OpPong, Payload: clone(b)})
	s.cond.Broadcast()
	s.mu.Unlock()
}

func (h *sessionHandler) OnClose(code CloseCode, reason []byte) {
	s := h.s
	s.mu.Lock()
	s.controls = append(s.controls, ControlEvent{Kind: OpClose, Code: code, Reason: clone(reason)})
	s.cond.Broadcast()
	s.mu.Unlock()
}

func clone(b []byte) []byte {
	if len(b) == 0 {
		return nil
	}
	out := make([]byte, len(b))
	copy(out, b)
	return out
}

func asClose(err error, target **CloseError) bool {
	ce, ok := err.(*CloseError)
	if !ok {
		return false
	}
	*target = ce
	return true
}
