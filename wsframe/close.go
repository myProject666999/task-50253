// Package wsframe reconstructs RFC 6455 WebSocket messages from an
// arbitrarily fragmented inbound byte stream.
//
// The parser is a pure state machine: bytes may arrive one at a time or in
// multi-megabyte chunks, and the emitted sequence of messages and control
// events is independent of how the transport segmented them. Each connection
// owns its own [Parser] and its state is small and allocation-free on the hot
// path, which lets a single process hold the parsing state for roughly one
// hundred thousand idle connections.
//
// The parser speaks the server side of the masking rules: every client frame
// MUST be masked, and an unmasked client frame is a connection error.
package wsframe

import "fmt"

// CloseCode is an RFC 6455 section 7.4 connection close status code.
type CloseCode uint16

const (
	// CloseNormal is a normal closure; the connection is going away.
	CloseNormal CloseCode = 1000
	// CloseGoingAway means an endpoint is disappearing (server down, page navigated).
	CloseGoingAway CloseCode = 1001
	// CloseProtocolError signals a protocol violation.
	CloseProtocolError CloseCode = 1002
	// CloseUnsupportedData means the endpoint received data of a type it
	// cannot accept, for example text that is not valid UTF-8.
	CloseUnsupportedData CloseCode = 1007
	// ClosePolicyViolation signals a generic policy violation. The parser
	// uses it when a connection's buffered backlog exceeds the configured
	// cap and the application has not defined a more specific code.
	ClosePolicyViolation CloseCode = 1008
	// CloseMessageTooLarge means a message exceeded the configured maximum.
	CloseMessageTooLarge CloseCode = 1009
	// CloseMandatoryExtension means the server expected a negotiation that
	// the client did not provide. The parser does not emit this itself.
	CloseMandatoryExtension CloseCode = 1010
	// CloseInternalError signals an unexpected condition that prevented
	// fulfillment of the request.
	CloseInternalError CloseCode = 1011
)

// String returns the conventional name of a close code.
func (c CloseCode) String() string {
	switch c {
	case CloseNormal:
		return "normal closure"
	case CloseGoingAway:
		return "going away"
	case CloseProtocolError:
		return "protocol error"
	case CloseUnsupportedData:
		return "invalid UTF-8 payload data"
	case ClosePolicyViolation:
		return "policy violation"
	case CloseMessageTooLarge:
		return "message too big"
	case CloseMandatoryExtension:
		return "mandatory extension"
	case CloseInternalError:
		return "internal server error"
	default:
		if c >= 3000 && c <= 4999 {
			return "private use code"
		}
		return "reserved/invalid code"
	}
}

// CloseError is returned, or delivered through [EventHandler.OnClose], when
// the parser decides the connection must be terminated. It carries the exact
// status code required by RFC 6455 and a human-readable reason.
type CloseError struct {
	Code   CloseCode
	Reason string
}

func (e *CloseError) Error() string {
	if e.Reason == "" {
		return "wsframe: connection close " + itoa(int(e.Code))
	}
	return "wsframe: connection close " + itoa(int(e.Code)) + ": " + e.Reason
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [8]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func protocolError(format string, args ...any) error {
	return &CloseError{Code: CloseProtocolError, Reason: fmt.Sprintf(format, args...)}
}

func dataError(format string, args ...any) error {
	return &CloseError{Code: CloseUnsupportedData, Reason: fmt.Sprintf(format, args...)}
}

func sizeError(format string, args ...any) error {
	return &CloseError{Code: CloseMessageTooLarge, Reason: fmt.Sprintf(format, args...)}
}
