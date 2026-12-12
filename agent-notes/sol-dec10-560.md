<!-- codex-stop: 01a26278-8451-7ef3-b416-50d59bc54736 -->
- [x] Record pinned Toast, current Barn, and required compatibility choices. | Evidence: source trace below, managed audits 4 passed on each engine, wake controls 2 passed on each engine.
- [x] Commit the source-backed proposal and draft the coordinator handoff. | Evidence: commit "Document TCP and Telnet input limit compatibility" and draft below.

Barn already bounds the two partial buffers in #560. [PR #568](https://github.com/MongooseMoo/barn/pull/568)
shipped the 5 MiB checks and the close path. The remaining compatibility
question is whether to preserve Barn's current byte-boundary behavior or
match Toast's dependence on transport read boundaries.

## 1. Pinned Toast input

- **Text.** The stock WSL profile pins the Release build and
  `src/include/options.h`. The actual header's SHA-256 matches the manifest.
  `MAX_LINE_BYTES` is 5,242,880 bytes. `pull_input` checks the accumulated
  input stream before each transport pull of up to 1,024 raw bytes. The
  text decoder appends graph characters, space and tab, applies the enabled
  backspace/delete option, and dispatches on CR or LF with CRLF paired. The
  line ceiling depends on when the input stream is checked relative to a
  pull and a delimiter. EOF on this TCP path closes without delivering a
  partial line. See the profile's pinned `src/include/options.h:225–266`
  and `src/network.cc:409–419,472–571`.
  [Barn's Toast profile](../profiles/toast/stock-wsl-testdb.json)
- **Binary.** At a successful pull, the connection's current MOO `binary`
  option selects direct byte encoding and dispatch instead of text
  interpretation. A pending text prefix shares that stream. The dispatch
  resets the stream and CR pairing. The binary representation leaves the
  permitted printable bytes literal and encodes other bytes as `~HH`.
  This is a MOO connection setting. See pinned `src/network.cc:540–550`
  and `src/utils.cc:673–686`.
- **Telnet.** While decoding text, the control parser keeps its state across
  reads and checks its captured raw bytes before consuming the next parser
  byte. The stream is reset when a new control begins. Negotiation and
  complete subnegotiation reach the task queue through
  the binary-escaped OOB stream. Completed controls from one pull can share
  an OOB event. The parser's close signal follows the existing network
  teardown. RFC 854 and RFC 855 specify IAC framing, escaped IAC, and
  subnegotiation termination. The 5 MiB ceiling comes from Toast
  `src/network.cc:383–468,1450–1479`.
  [RFC 854](https://www.rfc-editor.org/rfc/rfc854.html)
  [RFC 855](https://www.rfc-editor.org/rfc/rfc855.html)

The completed-task queue separately counts encoded bytes, suspends input
above 65,536 and resumes below 32,768. `connect_timeout` controls pre-login
idle time. These thresholds govern different stages. See pinned
`src/tasks.cc:226–227,573–582,1075–1130` and `src/include/options.h:225–249`.

## 2. Barn ownership

`server/transport.go` owns the two partial buffers, with the same fixed
5 MiB threshold applied per new text-parser byte. The existing read error
flows through connection cleanup. TCP, TLS, outbound TCP and WebSocket
Telnet reuse this parser. WebSocket messages have a separate 1 MiB limit.
The binary reader consumes an already-buffered read, appends its encoding to
the pending text prefix, and resets the stream and CR state on delivery.
The current config parser exposes no operator setting for a TCP partial
input ceiling. The input processor chooses mode and applies the pre-login
idle deadline. The queue buffer applies backpressure after assembly,
limiting ordinary outstanding decoded transport input to 16 events and
using the same numeric byte budget. It admits one completed message alone
when the byte budget is empty, so the framing policy belongs in the transport.
See `server/transport.go:121–294`, `server/input_buffer.go:8–56`,
`server/input_processor.go:136–262`, `server/connection_manager.go:395–462`,
`server/websocket_telnet.go:19–58`, `config/options.go`, and `config/parser.go`.

Source comparison also identifies separate ordinary semantic differences.
Barn accepts high bytes in text and drops backspace/delete. It can return a
partial text line on EOF and returns a completed Telnet command immediately.
Toast uses its text character filter and edit option, ends the TCP stream on
EOF, and collects controls within a pull. These behaviors need their own
compatibility decisions if brought into scope.

## 3. Operator decisions

1. Decide whether close-at-the-next-parser-byte remains the compatibility
   contract or whether text must track the pinned build's pull boundary.
   Keeping the current policy preserves a deterministic byte ceiling
   independent of transport segmentation. Pull-based parity changes
   acceptance close to the ceiling.
2. Confirm whether operators need a value other than the existing 5 MiB
   per-buffer constant. A requested override would need a scope and units
   (assembled text bytes and raw Telnet command bytes), range validation,
   and defaults that preserve current installations. Stay with the existing
   close and logging behavior unless the operator chooses a new outcome.
3. State whether ordinary text/filtering, EOF, or grouping compatibility is
   in scope. Keep the separate MOO binary setting, completed-event
   backpressure, and WebSocket message limit as separate contracts.

## Proposal

Keep the existing transport implementation and document the precise bound
and the deliberate read-boundary difference. Make any option or wire
behavior change a separately approved implementation. First use tiny,
fully terminated managed fixtures for relevant text, binary and Telnet
transitions. If exact boundary parity is approved later, cover the
accounting with an offline in-memory harness using a small test threshold.

The historical #568 record reports threshold/log agreement on its selected
cases. It does not establish equivalence under all transport segmentation.
This research uses fresh ordinary fixtures and source evidence for the
limit. The behavior at or beyond the full ceiling is unverified in this run.

## Managed receipts

The managed audit covering admission, text interleaved with negotiation,
short subnegotiation and small binary delivery reported `4 passed, 16 deselected`
on each engine. Admission and the pre-login binary/text transition reported
`2 passed, 2 deselected` on each engine. Managed sessions used isolated
disposable database copies. Private command, fixture hash and JUnit receipts
are retained under `.tmp/research/`.

## PR draft

Document TCP and Telnet input limit compatibility

Record the Toast and Barn parser limits, the separate flow-control budgets,
and the policy decisions required for any wire behavior change. The proposal
preserves the existing parser bound and distinguishes it from Toast's
transport-read boundary. Managed ordinary input and capability admission
passed on both engines.

Refs #560.
