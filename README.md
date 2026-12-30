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
echo unless the host negotiates echo. The NVT display handles ANSI cursor movement, editing, scroll regions and basic colors.

`CodePage` supports the existing single-byte maps. Character Sets replies
identify CP037, CP1047 and CP1140; other supplied maps do not advertise an
unverified identity. The CP310 graphic/APL set supports display, input through
`Type`, field/character charset selection, and host readback. Underscored APL
letters use `Cell.Underline`; enter them as a capital letter followed by Unicode
combining low line (`Type("A\u0332")`).

For mixed EBCDIC displays set `Config.CCSID` or pass `-codepage` with
930/939 (Japanese), 933 (Korean), 935 (Simplified Chinese) or 937 (Traditional
Chinese). Use one of `CCSID` and `CodePage`. Mixed sessions support binary
transfers. Text transfer conversion and printers use single-byte sessions.
`Cell.DBCS` marks lead and trail positions. `Screen.Text()` retains one rune
per address. `DisplayText()` drops trail cells. Hidden fields stay blank.
Regenerate the bundled tables with `python3 docs/gen_dbcs.py` using the pinned
Unicode ICU release and checksums. See [Unicode license](docs/UNICODE-LICENSE.txt).

Set `Typeahead: true` to queue keys while waiting for the host. The default
still returns `ErrLocked`. Queues are capped at 64 KiB and 1,024 actions; overflow
clears the queue and sets `LockOverflow`. `Reset`, disconnect, BIND, UNBIND and
entry into NVT or SSCP-LU mode discard queued input. A queued input error stops the
queue; field errors retain their normal lock, and other errors set `LockInput`.
Queued keys resume after the host unlocks the keyboard.

`NullSpace: true` preserves leading and embedded null positions as spaces when
sending user-edited fields, while retaining character attributes and leaving
trailing nulls suppressed. Insert mode can then use trailing spaces as room.
The default retains normal 3270 null suppression. A host-set MDT alone does not
trigger conversion.

For hosts with negotiation quirks, `DisableTN3270E: true` forces classic
TN3270, and `TerminalType` overrides the generated terminal identity.
`LUNames: []string{"LU01", "LU02"}` tries resources in order after LU-related
rejections; use it instead of `LUName`. An empty candidate requests any
available LU. Classic TN3270 cycles candidates when the host repeats its
Terminal Type request. Device-type errors are reported rather than retried
against unrelated LUs.

## IND$FILE transfers

Log on and reach an unlocked IND$FILE command prompt before starting a transfer.
The library supports host-selected DFT structured-field transfers and CUT
screen-based transfers, including binary data and UTF-8 text conversion.
The current input field is cleared after the command passes preflight checks;
normal keyboard input is reserved until the transfer finishes.

```go
transfer, err := s.StartTransfer(ctx, kalium3270.TransferConfig{
    HostFile:    "'USER.DATA'",
    Destination: output, // caller-owned io.Writer; exactly one stream is required
    Text:        true,   // false preserves binary bytes
})
if err != nil {
    return err
}
return transfer.Wait()
```

Use `Source: input` with an `io.Reader` to upload. **PUT may replace existing
host data.** Set `Append: true` only when host-side append is intended.
`Host` accepts `tso` (the default), `vm` or `cics`; dataset allocation and record
format defaults remain the host's responsibility. The library never chooses a
local filename, truncates a local file, or owns/closes the supplied streams.
Partial downloads remain available after an error; always check `Wait`/`Err`.
Buffered destinations implementing `Flush() error` are flushed before success.

`StartTransfer` returns after sending the command. Use `Updates`, `Bytes`,
`Protocol`, `Done`, `Wait` and `Err` for background progress and completion.
The context covers the whole operation; `Cancel` requests an abort. Input stays
reserved until the host acknowledges an abort or restores a command prompt;
`Close` ends an unresponsive session. Reader/writer calls must return promptly,
because arbitrary caller I/O cannot be interrupted by a context.

## 3287 printer sessions

Use a dedicated connection with a caller-owned output writer:

```go
printer, err := kalium3270.Dial(ctx, kalium3270.Config{
    Address: "host.example.com:992",
    TLS:     &tls.Config{},
    LUName:  "TERMLU",
    Printer: &kalium3270.PrinterConfig{
        Output:    spool,
        Associate: true, // request the printer associated with TERMLU
    },
})
```

Without `Associate`, the LU identifies the printer itself. Association requires
TN3270E. Classic TN3270 printer connections are also supported, with printer
status responses. TN3270E negotiates DATA-STREAM-CTL, SCS-CTL-CODES and responses.

Output is a UTF-8 text spool with page breaks. It handles formatted and
unformatted 3270 print data, hidden fields, SCS cursor/line/page controls,
margins, tabs, split control sequences and transparent printer bytes.
Transparent bytes are passed through unchanged: send this output to a file or
printer, not a terminal display. Font styling and page-image/PDF rendering are
not provided. Unsupported controls and output failures are reported to the
host before the session ends; they are also available through `Session.Err`.

`PrinterConfig.EndJob` optionally runs after a complete job is written and
flushed. `PrinterStatus` reports completed jobs and written bytes. Callbacks
must return promptly and must not call session methods. Incomplete jobs are
flushed as partial output on disconnect and reported with `io.ErrUnexpectedEOF`;
they do not increment the completed-job count. The caller owns final output
storage, OS printer integration, and any spool-file rotation.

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
go run ./cmd/k3270 [-tls|-starttls] [-model 2] [-lu NAME] [-codepage 037|1047|1140|930|933|935|937|939] \
  [-rows 60 -cols 132] [-typeahead] [-null-space] [-tn3270] host:port
```

Ctrl+] quits. `-lu LU01,LU02` supplies fallback candidates; `-terminal-type`
overrides the terminal identity.

To transfer a file, configure it when connecting, log on normally, then press
Alt+t (or Ctrl+A then t) at an IND$FILE command prompt:

```
go run ./cmd/k3270 -get "'USER.DATA'" -file downloaded.bin host:port
go run ./cmd/k3270 -put "'USER.DATA'" -file upload.txt -text -allow-put host:port
```

`-host tso|vm|cics` selects command syntax. Transfers run in the background;
the status line shows progress. Downloads create new files with mode 0600 and
refuse to overwrite existing files. Failed/partial downloads are retained.
`-allow-put` explicitly authorizes potential replacement of host data.

A printer connection runs without a terminal widget and creates a new spool:

```
go run ./cmd/k3270 -tls -printer jobs.txt -lu TERMLU -associate host:992
```

The spool is never overwritten, is flushed/synced on job completion, and
retains partial output on error. Omit `-associate` to select a printer LU directly.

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
| Configured file transfer | Alt+t |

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
`X CHARACTER` in the status line. Use `vt.Options.Compose` to override or extend the defaults. Consuming applications such as KaliumTerm still need to update
the library version and bind their keypad controls to these actions.

## Automation

`Wait(ctx, predicate)` checks the current snapshot and waits for matching updates.
Each waiter observes changes independently. The predicate may call session methods.
`Screen.Region(row, col, height, width)` and `FieldText(row, col)` extract
visible text from zero-based coordinates.

```go
login := kalium3270.Macro{Name: "login", Steps: []kalium3270.Action{
    kalium3270.Until(func(sc kalium3270.Screen) bool {
        return sc.Formatted && sc.Lock == kalium3270.Unlocked
    }),
    kalium3270.Text("userid"),
    kalium3270.Key((*kalium3270.Session).Enter),
}}
err := login.Run(ctx, s)
```

Macros check cancellation between steps and report the first failed step.
Use a context deadline for host waits. `Config.TraceBuffer` enables a bounded
`Trace()` channel of option, record, key, AID and restore events. Events carry
metadata only. `DroppedEvents()` counts overflow. Stop reading on `Done()`.
Snapshots include `PendingKeys` and the last `ResponseTime`.

## Host sessions

`Session.BindInfo()` returns the primary LU, request unit limits and
screen sizes. `UnlockOnBind` allows input before the first keyboard restore.
The default waits for the host. UNBIND clears negotiated information.

Hosts can create, activate, scroll and destroy character partitions. They can
also resize viewports while preserving the presentation space. The display
supports 16 nonoverlapping viewports sharing 16,383 addresses.
`Snapshot()` shows the display with the active `Partition` and cursor.
`PartitionSnapshot(id)` reads one full presentation space, including rows
outside its window. Erase/Reset restores the implicit partition.
NVT supports cursor movement, basic SGR colors, scrolling regions and
line and character editing. SSCP-LU accepts unformatted input and line controls.

## Editing fields

`Cell.Validation` and `Cell.Outline` expose the extended field attributes.
VT draws the horizontal edges. Both vertical edges are exposed in snapshots.
Mandatory entry checks the modified bit on submission. Mandatory fill checks
edited fields on exit. `Reset` clears `LockValidation`. Trigger fields send
an AID on exit and wait for a host reply. `FieldEnd`, `DeleteField`,
`TestRequest` and `Paste(text, PasteOptions{KeepMargin: true, SkipProtected: true})`
are available to Go clients. `TestRequest` sends the 3270 test header.
`SysReq` switches sessions through negotiated TN3270E SYSREQ.

## VT configuration

`Terminal.Configure(vt.Options{History: 16, Crosshair: true})` enables
Page Up and Page Down through the last 16 distinct rendered screens. History
defaults to zero. `Scroll(n)` moves back by n frames, `Live()` returns to
the host, and `Capture()` copies the selected snapshot. `PrintText(w)`
exports masked text. Configuring the terminal clears history.

`Options.Keymap` maps Alt or Ctrl+A command runes to Go session callbacks.
Callbacks should return promptly. `Compose` overrides two-rune combinations.
`Uppercase` and `VisibleControls` affect display only. `Paste` applies
the library's margin and protection options to bracketed paste.

## Checking compatibility

Use `go test -race -p 2 ./...` for the synthetic host suite. To check a live
mixed session, open a disposable input field with the matching CCSID and
type mixed Latin and local text. Check the display after pressing Enter and
again after retrieving the saved field from the host. Compare readback with a
known host-byte sample. Check that the host restores the keyboard after a
trigger and that activating a second viewport routes subsequent input to it.

## Implementation limits

- Graphics beyond CP310 character drawing
- Overlapping viewports, graphics partitions and addressable-point units
- SSCP-LU switching outside negotiated TN3270E

### Host compatibility

This is not yet a complete replacement for x3270. Models 2–5, configured
oversized screens, BIND screen dimensions, NVT fallback, STARTTLS and mixed EBCDIC
Character Sets replies are supported with the limits described above.
SysReq requires negotiated TN3270E SYSREQ support.
File transfers require a working IND$FILE program on the host. Printer output
is a text/raw-byte spool, not a full physical printer or page-image renderer.

Real-host validation remains limited to logon, TSO and the ISPF menu on MVS
3.8j TK5 over classic TN3270 without TLS. TN3270E, TLS, STARTTLS and the new
compatibility, transfer and printer features have synthetic-host/unit tests; z/OS and z/VM
interoperability has not been established.

## License

Kalium3270 is dual licensed:

- [AGPL-3.0](LICENSE), free of charge, including for commercial use that
  complies with its terms.
- A [commercial license](COMMERCIAL.md), for use without the AGPL obligations.

Contributions need the [contributor agreement](CLA.md).
