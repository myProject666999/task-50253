# wsframe

`wsframe` reconstructs RFC 6455 WebSocket messages from an arbitrarily
fragmented inbound byte stream. It is the parsing core a real-time
transcription access service calls once per connection read: feed it whatever
bytes arrived, regardless of size or where frame boundaries fall, and it
emits the same message sequence you would get if the whole stream had been
buffered first.

## Why this exists

Three production symptoms pointed at the byte-stream reassembly layer:

- Chinese transcriptions occasionally closed the connection with **1007**
  even though the text was legal — a UTF-8 check that did not carry state
  across frame/network boundaries.
- Server **pings** got **pongs** whose payload did not match, and large
  transcriptions sometimes lost a tail — interleaving and reassembly were not
  handled as an order-preserving stream.
- Frames arrive with headers split, messages spread across many chunks, and
  heartbeats wedged between fragments. The parser must make segmentation
  irrelevant.

## Correctness model

The parser is a pure per-connection state machine. Feeding N bytes one at a
time or several megabytes at once produces byte-identical output.

### Framing and masking (RFC 6455 §5)

- Every client frame **must be masked**. An unmasked client frame closes the
  connection with **1002**.
- Masking is removed in place; a payload split across reads unmaskes correctly
  because the masking position is tracked from the start of each frame.
- Length encodings are validated for minimality at every boundary: 125 / 126 /
  65535 / 65536 are all handled, a length expressible in fewer bytes is a
  **1002** error, and a 64-bit length with its high bit set is rejected.
- Control frames (close/ping/pong) carry at most 125 bytes, are never
  fragmented, and are reported as soon as their own bytes arrive — never held
  behind a large data message they were interleaved with.

### Streaming UTF-8 (RFC 6455 §5.6, RFC 3629)

Validation state is carried across both fragments and network reads. A Han
character whose three bytes land in three separate one-byte deliveries is
still accepted. The validator enforces:

- overlong encodings (including `C0/C1`, `E0 80..9F`, `F0 80..8F`),
- surrogate code points (`ED A0..BF`),
- code points above U+10FFFF (`F4 90..`),
- stray continuation bytes and truncated terminal sequences.

On invalid text the connection closes with **1007** at the first illegal
byte, and the valid prefix already delivered is not revoked. A close-frame
reason that is not valid UTF-8 also yields 1007.

### Standard close codes

| Condition | Code |
|---|---|
| Unmasked client frame, bad RSV, unknown opcode, non-minimal length, 64-bit high bit, fragmented/oversized control frame, bad close code | 1002 |
| Invalid UTF-8 in text or close reason, truncated terminal sequence | 1007 |
| Message exceeds the configured maximum (default 16 MiB) | 1009 |
| Per-connection backlog exceeds the cap (default 1 MiB) | 1008 |

RSV bits are only accepted when an extension has explicitly been negotiated.
Close status codes follow §7.4.1 (1000–1011, 3000–3999, 4000–4999); a
one-byte close body is rejected.

## Backpressure and connection isolation

`Session` wraps a parser with a bounded per-connection queue:

- backlog over `MaxBacklog` closes only that connection with **1008**;
- a slow consumer never blocks or delays other connections, which own
  independent sessions;
- abnormal disconnect keeps fully received messages valid and flags any
  unfinished message as incomplete;
- `SessionPool` recycles parser state so closed connections return their
  memory promptly rather than waiting on garbage collection.

## Performance

Measured on the reference host (single core, Intel Xeon with AVX2):

| Workload | Throughput |
|---|---|
| Masked ASCII, end-to-end parse | ~4 GB/s |
| Masked mixed ASCII/CJK (typical transcription) | ~1.5–2.1 GB/s |
| Masked pure CJK | ~0.9–1.2 GB/s |
| AVX2 unmask alone | >15 GB/s |

- Per-connection parser state: **264 bytes**; a full `Session` is 176 bytes
  plus bounded buffers — comfortably under the 4 KiB budget.
- 100 000 live parsers occupy roughly **29 MB** (~288 bytes each).
- A 16 MiB message does not grow the parser struct; payload streams through
  the handler instead of being buffered.
- Control-frame delivery p99 is a few hundred nanoseconds; the first payload
  of a maximum-size message is reachable in tens of microseconds.

The hot path has no per-message heap allocations on the parser itself. On
amd64, unmasking uses AVX2 when the CPU supports it (detected via CPUID) and
falls back to a portable word-at-a-time Go implementation otherwise; small
reads deliberately use the Go path to avoid vector setup overhead. All
assembly has a pure-Go fallback for other architectures.

## Layout

```
wsframe/
  close.go             Close codes and CloseError
  events.go            Opcode and the EventHandler interface
  parser.go            Frame state machine and protocol enforcement
  utf8.go              Streaming RFC 3629 validator
  mask.go              Portable unmasking
  mask_amd64.s         AVX2 unmasking (+ cpuid_amd64.s)
  utf8_amd64.s         AVX2 byte-range primitive
  session.go           Bounded queue, backpressure, disconnect semantics
  pool.go              Session/parser recycling
  cmd/demo/            End-to-end fragmented-stream demo
```

## Usage

```go
h := &myHandler{}                 // implements wsframe.EventHandler
p := wsframe.New(h, wsframe.Config{MaxMessageSize: 16 << 20})

for {
    n, err := conn.Read(buf)      // any size, any boundary
    if err != nil { /* transport gone */ session.MarkDisconnected() }
    if _, perr := p.Write(buf[:n]); perr != nil {
        var ce *wsframe.CloseError
        if errors.As(perr, &ce) { /* send ce.Code then close */ }
    }
}
```

Run the demo and the tests:

```sh
go run ./cmd/demo
go test ./...
go test -fuzz=FuzzParserRobust -fuzztime=30s .
```
