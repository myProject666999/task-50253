package wsframe

import "sync"

// SessionPool recycles [Session] objects so the parsing state of closed
// connections is returned promptly instead of waiting on garbage collection.
// Recycling keeps the steady-state cost of holding roughly one hundred
// thousand idle connections bounded: a fresh session reuses a recycled
// parser's fixed arrays rather than allocating new ones.
type SessionPool struct {
	cfg  SessionConfig
	pool sync.Pool
}

// NewSessionPool creates a pool whose sessions all use cfg.
func NewSessionPool(cfg SessionConfig) *SessionPool {
	sp := &SessionPool{cfg: cfg}
	sp.pool.New = func() any {
		return NewSession(cfg)
	}
	return sp
}

// Get returns a session, reusing a recycled one when available. The returned
// session is in its initial open state regardless of its previous life.
func (sp *SessionPool) Get() *Session {
	s := sp.pool.Get().(*Session)
	s.reset()
	return s
}

// Put returns a session to the pool after its connection has closed. Call it
// once the application has drained everything it needs from the session. The
// session's queued data is dropped and its parser state is reinitialized.
// Recycling is synchronous, so the per-connection parsing state is released
// well within the one-second budget rather than waiting for a GC cycle.
func (sp *SessionPool) Put(s *Session) {
	if s == nil {
		return
	}
	s.reset()
	sp.pool.Put(s)
}

// reset clears all per-connection state while retaining the allocated
// backing arrays, which is what makes recycling cheap.
func (s *Session) reset() {
	s.mu.Lock()
	s.backpressureErr = nil
	s.queue = s.queue[:0]
	s.controls = s.controls[:0]
	s.backlog = 0
	s.closed = false
	s.closeErr = nil
	s.incomplete = false
	s.buf = s.buf[:0]
	s.pendingOpcode = 0
	s.parser.Reset(&sessionHandler{s: s}, s.cfg.Parser)
	s.mu.Unlock()
}
