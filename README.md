# Kalium3270

A TN3270 / TN3270E client library in Go, for 3270 mainframe sessions.

**Status: early.** Logon, TSO and the ISPF menu work against MVS 3.8j TK5 on
Hercules, over classic TN3270 without TLS. TN3270E and TLS are tested only
against fake hosts written from the RFCs. It has not been run against z/OS or
z/VM.

## Screens

MVS 3.8j TK5, as received by this library and rendered to an image:

![TK5 logon screen](docs/tk5-logon.png)

![ISPF primary option menu on TK5](docs/tk5-ispf.png)

**Security: without TLS everything, passwords included, crosses the network in
plain text.** Use TLS whenever the host offers it. Certificates are verified
unless your own `tls.Config` turns that off. Set `StartTLS: true` to require a
Telnet STARTTLS upgrade; `TLS` then configures the upgrade instead of TLS from
connection start. A refused or failed upgrade never falls back to plain text.

## Library

```go
s, err := kalium3270.Dial(ctx, kalium3270.Config{
	Address: "host.example.com:992",
	TLS:     &tls.Config{}, // nil for plain TCP
	Model:   2,             // 2, 3, 4 or 5
})
if err != nil {
	return err
}
defer s.Close()

for range s.Updates() { // coalesced change notifications
	sc := s.Snapshot()
	if sc.Lock == kalium3270.Unlocked && sc.Formatted {
		s.Type("userid")
		s.Enter()
		break
	}
	if s.Err() != nil {
		return s.Err()
	}
}
```

`ctx` bounds only `Dial`. `Session` is safe for concurrent use. Keyboard errors
(typing into a protected or numeric field, no room to insert) lock the keyboard
until `Reset`, as on a real terminal.

`Rows` and `Cols` optionally set an oversized alternate screen, within the
14-bit addressing limit of 16,383 cells. Both must be set, with at least 24 rows
and 80 columns. BIND images can select default and alternate dimensions within
that configured maximum; invalid dimensions are rejected without resizing.
`vt.Resize` changes only the local viewport.

NVT text prompts are displayed before 3270 negotiation, and TN3270E NVT records
are supported. `Screen.NVT` identifies text mode. Input uses UTF-8, with local
echo unless the host negotiates echo. The NVT display handles basic ANSI cursor,
erase and scrolling controls; it is not a full VT emulator.

`CodePage` supports the existing single-byte maps. Character Sets replies
identify CP037, CP1047 and CP1140; other supplied maps do not advertise an
unverified identity. The CP310 graphic/APL set supports display, input through
`Type`, field/character charset selection, and host readback. Underscored APL
letters use `Cell.Underline`; enter them as a capital letter followed by Unicode
combining low line (`Type("A\u0332")`).

Set `Typeahead: true` to queue keys while waiting for the host. The default
still returns `ErrLocked`. Queues are capped at 64 KiB and 1,024 actions; overflow
clears the queue and sets `LockOverflow`. `Reset`, disconnect, BIND, UNBIND and
entry into NVT or SSCP-LU mode discard queued input. A queued input error stops the
queue; field errors retain their normal lock, and other errors set `LockInput`.
Queued keys resume after the host unlocks the keyboard.

## Terminal widget (`vt`)

`vt.New(session, rows, cols)` returns an `io.ReadWriteCloser` that speaks xterm
escapes, with `Resize(rows, cols uint16)` and `Wait()`. `Read` returns output
that draws the screen; `Write` takes the bytes the terminal sends for keys,
pastes and mouse clicks. A status line is drawn below the screen when the
terminal is tall enough; a smaller terminal shows the screen clipped.

A paste never presses Enter or a PF key: line breaks move to the next line, tabs
to the next field, and it stops at the first field error. In NVT mode, a paste
stops at its first line break to avoid submitting a host command.

## Example client

```
go run ./cmd/k3270 [-tls|-starttls] [-model 2] [-lu NAME] [-codepage 037|1047|1140] \
  [-rows 60 -cols 132] [-typeahead] host:port
```

Ctrl+] quits.

## Keys

Where a key lists `Alt+x`, `Ctrl+A` then `x` does the same, for terminals that
do not send Alt (for example macOS with Option not set as Alt).

| 3270 | Key |
|---|---|
| Enter | Enter |
| Newline | Ctrl+J, Ctrl+Enter, Alt+n |
| Tab, BackTab | Tab, Shift+Tab |
| Cursor | arrows, mouse click |
| Home | Home |
| Erase EOF | End |
| Erase previous character | Backspace |
| Delete character | Delete |
| Insert mode | Insert, Alt+i |
| Erase input | Alt+e |
| Reset | Esc, Alt+r |
| PF1-PF12 | F1-F12 |
| PF13-PF24 | Shift+F1-F12, or Ctrl+A then F1-F12 |
| PA1, PA2, PA3 | Alt+1, Alt+2, Alt+3 |
| Clear | Alt+c |
| Attn | Alt+a |
| SysReq (TN3270E only) | Alt+s |
| Dup, Field Mark | Alt+d, Alt+f |
| Cursor Select | Alt+l |
| Next word, previous word | Ctrl+Right, Ctrl+Left; Alt+w, Alt+b |
| Delete previous word | Ctrl+W, Alt+x |
| Compose | Alt+o, then two characters |

Esc takes effect after 50 ms, the time allowed for the rest of an escape
sequence. A key typed within that time counts as Alt+key.

The library exposes `Dup`, `FieldMark`, `CursorSelect`, `NextWord`,
`PreviousWord` and `DeleteWord`. Dup and Field Mark preserve their special host
bytes and render as `*` and `;`; both obey the strict numeric-field lock.
Cursor Select supports the single-byte `?`, `>`, blank/null and `&` designators.

Compose belongs to the terminal adapter: `Terminal.Compose()` or Alt+o starts
it. Accent keys precede letters: `'e` gives é, `"u` gives ü, `~n` gives ñ.
Other pairs include `<<`, `>>`, `ss`, `/o`, `/O`, `ae`, `AE`, `oc`, `or`, `!!`,
`??`, `c/`, `L-` and `ox`. Esc cancels; invalid or unmappable compositions show
`X CHARACTER` in the status line. This is a fixed map, not x3270's configurable
Compose maps. Consuming applications such as KaliumTerm still need to update
the library version and bind their keypad controls to these actions.

## Not implemented

- IND$FILE, printer sessions, SCS control codes and DATA-STREAM-CTL
- Graphics beyond CP310 character drawing, and DBCS
- Field validation and outlining, explicit partitions and runtime host-screen resizing
- BIND interpretation beyond screen dimensions
- SysReq and SSCP-LU outside TN3270E; SSCP-LU handles only text and new lines
- LU-name lists and fallback between candidate LUs

### Compatibility limits

This is not yet a complete replacement for x3270. Models 2–5, configured
oversized screens, BIND screen dimensions, NVT fallback, STARTTLS and single-byte
Character Sets replies are supported with the limits described above.
SysReq requires negotiated TN3270E SYSREQ support.

Real-host validation remains limited to logon, TSO and the ISPF menu on MVS
3.8j TK5 over classic TN3270 without TLS. TN3270E, TLS, STARTTLS and the new
compatibility features have synthetic-host/unit tests; z/OS and z/VM
interoperability has not been established.

## License

Kalium3270 is dual licensed:

- [AGPL-3.0](LICENSE), free of charge, including for commercial use that
  complies with its terms.
- A [commercial license](COMMERCIAL.md), for use without the AGPL obligations.

Contributions need the [contributor agreement](CLA.md).
