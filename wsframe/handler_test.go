package wsframe

// recordingHandler stores every event for assertions. Payload bytes are
// copied because the parser's slices are only valid during the call.
type recordingHandler struct {
	starts []Opcode
	data   []byte
	ends   int
	pings  [][]byte
	pongs  [][]byte
	closes []closeEvent
}

type closeEvent struct {
	code   CloseCode
	reason []byte
}

func (h *recordingHandler) OnMessageStart(opcode Opcode) {
	h.starts = append(h.starts, opcode)
}

func (h *recordingHandler) OnMessagePayload(b []byte) {
	cp := make([]byte, len(b))
	copy(cp, b)
	h.data = append(h.data, cp...)
}

func (h *recordingHandler) OnMessageEnd() { h.ends++ }

func (h *recordingHandler) OnPing(b []byte) {
	cp := make([]byte, len(b))
	copy(cp, b)
	h.pings = append(h.pings, cp)
}

func (h *recordingHandler) OnPong(b []byte) {
	cp := make([]byte, len(b))
	copy(cp, b)
	h.pongs = append(h.pongs, cp)
}

func (h *recordingHandler) OnClose(code CloseCode, reason []byte) {
	cp := make([]byte, len(reason))
	copy(cp, reason)
	h.closes = append(h.closes, closeEvent{code: code, reason: cp})
}

func (h *recordingHandler) reset() { *h = recordingHandler{} }
