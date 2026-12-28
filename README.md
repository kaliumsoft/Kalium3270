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
unless your own `tls.Config` turns that off. STARTTLS is not supported.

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

## Terminal widget (`vt`)

`vt.New(session, rows, cols)` returns an `io.ReadWriteCloser` that speaks xterm
escapes, with `Resize(rows, cols uint16)` and `Wait()`. `Read` returns output
that draws the screen; `Write` takes the bytes the terminal sends for keys,
pastes and mouse clicks. A status line is drawn below the screen when the
terminal is tall enough; a smaller terminal shows the screen clipped.

A paste never presses Enter or a PF key: line breaks move to the next line, tabs
to the next field, and it stops at the first field error.

## Example client

```
go run ./cmd/k3270 [-tls] [-model 2] [-lu NAME] [-codepage 037|1047|1140] host:port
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

Esc takes effect after 50 ms, the time allowed for the rest of an escape
sequence. A key typed within that time counts as Alt+key.

## Not implemented

- IND$FILE, printer sessions, graphics, DBCS
- NVT mode (plain text sent before 3270 negotiation is discarded)
- BIND image contents, SCS control codes, DATA-STREAM-CTL, STARTTLS
- Character Sets query reply (some hosts may then not send line drawing)
- Field validation and outlining, explicit partitions, dynamic screen sizes
- Dup and Field Mark keys, word movement
- SysReq and SSCP-LU outside TN3270E; SSCP-LU handles only text and new lines

## License

Kalium3270 is dual licensed:

- [AGPL-3.0](LICENSE), free of charge, including for commercial use that
  complies with its terms.
- A [commercial license](COMMERCIAL.md), for use without the AGPL obligations.

Contributions need the [contributor agreement](CLA.md).
