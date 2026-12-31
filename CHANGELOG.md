# Changelog

All notable changes to Kalium3270 are documented in this file.

## [v0.4.2] — 2026-12-31

- Moved mixed EBCDIC code pages, graphic escape mappings and file transfer
  translation tables into `internal/codepage`. The public import path stays the same.

## [v0.4.1] — 2026-12-30

TLS hardening and reliability fixes since v0.4.0. All changes pass `go vet`,
`gofmt`, and `go test -race -count=1 ./...`.

### k3270 TLS

- **Verify certificates by default.** `-tls` and `-starttls` now document
  that certificates are verified and self-signed certs are rejected. ([#15])
- **`-tls-min-version` flag.** Defaults to TLS 1.2; old OS versions may opt
  down to 1.0/1.1, and testing can lock to TLS 1.3 only. ([#15])

### Transfer integrity (IND$FILE / DFT / CUT)

- **Send trigger AID on partial input without typeahead.** A trigger field
  that locks the keyboard now sends the trigger AID the host is waiting for
  and reports the partial input as an error, instead of silently dropping it.
  ([#12] follow-up)
- **Propagate truncation errors from binary upload reads.** `readData` now
  breaks on clean `io.EOF` and propagates `io.ErrUnexpectedEOF` instead of
  treating a truncated source as a successful transfer. ([#7])
- **Reject printer records before required STARTTLS completes.** Printer
  records arriving before the STARTTLS upgrade finishes are now rejected
  instead of being processed on a possibly-plaintext connection. ([#6])
- **Keep the screen intact when StartTransfer's send fails.** On send failure
  the transfer is cleared and the real screen is left untouched so the
  operator can retry. ([#4])

## [v0.4.0] — 2026-12-30

Security and reliability hardening from the repository audit (audit.md). Every
change below is a bug fix; no new features or dependencies are added. All PRs
pass `go vet`, `gofmt`, and `go test -race -count=1 ./...`.

### Transfer integrity (IND$FILE / DFT / CUT)

- **Reject transfer success when no data moved.** DFT and CUT previously
  reported transfer completion when the host closed or completed without a
  data channel ever being opened, and DFT accepted download data after the
  host closed the file channel. A transfer could thus report success with zero
  bytes transferred, silently replacing a complete host file with a partial
  copy or accepting an empty file as complete. ([#8](https://github.com/kaliumsoft/Kalium3270/pull/8), audit #1-#3)
  - Track opening, closing, and end-of-file on each `Transfer`.
  - DFT `TRANS03` completion now requires an opened data channel with either
    data moved or an explicit close of an empty file.
  - DFT download data after `Close` is rejected; CUT download data after
    `Close` is rejected; CUT `Close` requires an opened channel.
- **Propagate truncation errors from binary upload reads.** `readData` used
  `io.ReadFull` in binary mode and cleared both `io.EOF` and
  `io.ErrUnexpectedEOF`, treating a truncated source as clean EOF. A source
  that supplied some bytes and then reported truncation produced a successful
  transfer. `readData` now breaks on `io.EOF` (clean end of source) and
  propagates any other error, including `io.ErrUnexpectedEOF`. ([#8])
- **StartTransfer begins at address zero on unformatted screens.** On an
  unformatted screen the input field was cleared from the cursor, so anything
  typed before the cursor (e.g. `OLD`) was prefixed to the transfer command
  (`OLDIND$FILE GET USER.DATA`) and the keyboard stayed reserved. The cursor
  is now positioned at address zero before the size check and clearing, so the
  whole screen is cleared and the command is written from the start. ([#10], audit #5)
- **Keep the screen intact when StartTransfer's send fails.** A failed send
  left the session referencing a candidate screen that was never installed and
  a transfer that was never cleared. On send failure the transfer is cleared
  and the real screen is left untouched so the operator can retry. ([#9], audit #9)
- **Accept TK5 Set Cursor and Insert fields beside a transfer request.** TK5
  hosts send Set Cursor (`D04511`) and Insert (`D04711`), which ask for
  nothing, in the same record as a Get or Data Insert. The envelope preflight
  counted every field as a request and rejected these records as ambiguous
  multi-request transfers. These fields are now exempt from the request count.
  ([#8], TK5)
- **Reuse one field decoder in both transfer-parser passes.** The WSF envelope
  preflight and decode passes each repeated the same length and bounds checks,
  so they could drift about which bytes belong to a transfer. A single
  `nextField` decoder is now used by both passes (~10 duplicate lines removed).
  ([#14], audit #13)

### Printer reliability

- **Flush partial printer output on transport failures.** `run()` only flushed
  partial output on a local close or `io.EOF`; a TCP reset is a transport
  error, not `io.EOF`, so acknowledged but buffered print data was discarded
  instead of being written to the spool. Partial output is now flushed on any
  session end, preserving both the transport error and the incomplete-job
  error. ([#11], audit #6)

### Keyboard / partitions

- **Discard queued typeahead input when the active partition changes.** Queued
  typeahead keys hold `apply` functions bound to `s.screen`, but partition
  activation, switching, destruction, and replacement never cleared the queue.
  A key queued in a locked partition could then be applied to a different
  partition after activation — a password or command landing in another form,
  or a queued Enter submitting it. Queued input is now discarded on partition
  activation, switching, destruction, and `implicit()`. ([#9], audit #4)
- **Queue remaining input after a trigger field fires.** `Type("ABC")` in a
  one-character trigger field applied only `A`, returned `nil`, and dropped
  `BC`; enabling typeahead left zero pending keys. `enterText` now returns the
  unapplied remainder, which `Type` queues when typeahead is enabled (applied
  after the host replies and the cursor is restored to the resume point)
  or reports as a partial-input error otherwise. ([#12], audit #7)
- **Make all 24 PF keys check mandatory-entry fields.** The attention
  validation condition used hand-written ranges (`aid >= 0xf1`,
  `0xc1-0xcc`, `0x7a-0x7c`) that missed PF22-PF24 (`0x4a`, `0x4b`, `0x4c`),
  so those keys submitted forms with empty mandatory-entry fields. Function
  keys are now identified via the existing `pfAIDs` table, so every PF key and
  Enter runs `checkEntry` before submitting. ([#13], audit #8)

### Verification

- All changes are covered by regression tests and pass `go vet`, `gofmt`, and
  `go test -race -count=1 ./...` on all three packages (`kalium3270`,
  `cmd/k3270`, `vt`).
- Live mainframes, physical printers, extended fuzzing, Windows and macOS vet,
  generated mapping tables, and every test body remain outside this release's
  verification scope (as noted in audit.md).

[v0.4.0]: https://github.com/kaliumsoft/Kalium3270/compare/v0.3.1...v0.4.0
[v0.4.2]: https://github.com/kaliumsoft/Kalium3270/compare/v0.4.1...v0.4.2
[v0.4.1]: https://github.com/kaliumsoft/Kalium3270/compare/v0.4.0...v0.4.1
