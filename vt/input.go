package vt

import (
	"bytes"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	kalium3270 "github.com/kaliumsoft/Kalium3270"
)

const (
	escDelay  = 50 * time.Millisecond // wait for the rest of an escape sequence
	maxKey    = 64 << 10
	pasteEnd  = "\x1b[201~"
	prefixKey = 0x01 // Ctrl+A
)

type pasteState struct {
	pasteOpts kalium3270.PasteOptions
	margin    int
	paste     bool
	failed    bool // the paste hit a field error; discard the rest
	cr        bool // the last pasted byte was a carriage return
	left      int  // characters the paste may still enter
}

// commands are reached with Alt+key or with Ctrl+A then the key.
var commands = map[rune]func(session) error{
	'1': func(s session) error { return s.PA(1) },
	'2': func(s session) error { return s.PA(2) },
	'3': func(s session) error { return s.PA(3) },
	'a': session.Attn,
	'c': session.Clear,
	'e': session.EraseInput,
	'i': session.Insert,
	'n': session.Newline,
	'r': session.Reset,
	's': session.SysReq,
	'd': session.Dup,
	'f': session.FieldMark,
	'l': session.CursorSelect,
	'b': session.PreviousWord,
	'w': session.NextWord,
	'x': session.DeleteWord,
}

// Write handles keys, pastes and mouse reports from the terminal. Sequences may
// be split across calls. It blocks at most as long as a network write.
func (t *Terminal) Write(p []byte) (int, error) {
	select {
	case <-t.s.Done():
		return 0, io.ErrClosedPipe
	default:
	}
	t.wmu.Lock()
	defer t.wmu.Unlock()
	t.gen++
	if t.esc != nil {
		t.esc.Stop()
	}
	t.in = append(t.in, p...)
	for len(t.in) > 0 {
		n := t.key(t.in)
		if n == 0 {
			break
		}
		t.in = t.in[n:]
	}
	if len(t.in) > maxKey {
		t.in = nil
	}
	if len(t.in) > 0 && !t.paste {
		gen := t.gen
		t.esc = time.AfterFunc(escDelay, func() { t.timeout(gen) })
	}
	return len(p), nil
}

// timeout resolves an incomplete key: a lone Esc is Reset, anything else is dropped.
func (t *Terminal) timeout(gen uint64) {
	t.wmu.Lock()
	defer t.wmu.Unlock()
	if gen != t.gen {
		return
	}
	t.mu.Lock()
	browsing := t.offset > 0
	t.mu.Unlock()
	if !browsing && string(t.in) == "\x1b" {
		t.run(session.Reset)
	}
	t.in = nil
}

// run performs an action. Field errors show in the status line.
func (t *Terminal) run(f func(session) error) {
	t.cancelCompose()
	t.setPrefix(false)
	_ = f(t.s)
}

func (t *Terminal) setPrefix(on bool) (was bool) {
	t.mu.Lock()
	was, t.prefix = t.prefix, on
	t.mu.Unlock()
	if was != on {
		t.invalidate()
	}
	return was
}

func (t *Terminal) command(r rune) {
	t.mu.Lock()
	fn, mapped := t.options.Keymap[r]
	t.mu.Unlock()
	if mapped {
		t.cancelCompose()
		t.setPrefix(false)
		if s, ok := t.s.(*kalium3270.Session); ok && fn != nil {
			_ = fn(s)
		}
		return
	}

	if r == 't' {
		t.setPrefix(false)
		t.mu.Lock()
		handler := t.transferHandler
		t.mu.Unlock()
		if handler != nil {
			handler()
		}
		return
	}
	if r == 'o' {
		t.startCompose()
		return
	}
	if f := commands[r]; f != nil {
		t.run(f)
	}
}

// key handles the first key in b and returns its length, or 0 if it is incomplete.
func (t *Terminal) key(b []byte) int {
	if t.paste {
		return t.pasted(b)
	}
	t.mu.Lock()
	browsing := t.offset > 0
	t.mu.Unlock()
	if browsing {
		// Consume escape sequences as units so a paste start cannot become a command.
		if b[0] == 0x1b && (len(b) == 1 || b[1] == '[') {
			return t.escape(b)
		}
		return 1
	}
	switch c := b[0]; {
	case c == 0x1b:
		t.cancelCompose()
		return t.escape(b)
	case c == 0x17: // Ctrl+W
		t.run(session.DeleteWord)
	case c == '\r':
		t.run(session.Enter)
	case c == '\n':
		t.run(session.Newline)
	case c == '\t':
		t.run(session.Tab)
	case c == 0x7f || c == 0x08:
		t.run(session.Backspace)
	case c == prefixKey:
		t.cancelCompose()
		t.setPrefix(!t.setPrefix(false))
	case c < 0x20:
		t.cancelCompose()
		t.setPrefix(false)
	default:
		if !utf8.FullRune(b) {
			return 0
		}
		r, n := utf8.DecodeRune(b)
		switch {
		case t.composeKey(r):
		case t.setPrefix(false):
			t.command(r)
		case r != utf8.RuneError && unicode.IsPrint(r):
			t.cancelCompose()
			_ = t.s.Type(string(r))
		}
		return n
	}
	return 1
}

// escape handles a sequence starting with Esc.
func (t *Terminal) escape(b []byte) int {
	if len(b) < 2 {
		return 0
	}
	switch c := b[1]; c {
	case '[':
		for i := 2; i < len(b); i++ {
			switch {
			case b[i] >= 0x40 && b[i] <= 0x7e:
				t.csi(string(b[2:i]), b[i])
				return i + 1
			case b[i] < 0x20 || b[i] > 0x3f: // malformed: drop what came before
				return i
			}
		}
		return 0
	case 'O':
		if len(b) < 3 {
			return 0
		}
		if b[2] < 0x40 {
			return 2
		}
		t.ss3(b[2])
		return 3
	case ']', 'P', '_', '^': // control strings are replies; skip them
		for i := 2; i < len(b); i++ {
			if b[i] == '\a' {
				return i + 1
			}
			if b[i] == '\\' && b[i-1] == 0x1b {
				return i + 1
			}
		}
		return 0
	default:
		if c < 0x20 || c == 0x7f { // Esc, then another key
			t.run(session.Reset)
			return 1
		}
		if !utf8.FullRune(b[1:]) {
			return 0
		}
		r, n := utf8.DecodeRune(b[1:])
		t.command(r) // Alt+key
		return 1 + n
	}
}

// cursorKeys are the final letters shared by CSI and SS3 keys.
var cursorKeys = map[byte]func(session) error{
	'A': session.Up, 'B': session.Down, 'C': session.Right, 'D': session.Left,
	'H': session.Home, 'F': session.EraseEOF,
}

// fKeys maps CSI n~ numbers to function key numbers.
var fKeys = map[int]int{11: 1, 12: 2, 13: 3, 14: 4, 15: 5, 17: 6, 18: 7, 19: 8, 20: 9, 21: 10, 23: 11, 24: 12}

// pf sends function key n; Shift or the command prefix add 12.
func (t *Terminal) pf(n int, shift bool) {
	if t.setPrefix(false) || shift {
		n += 12
	}
	_ = t.s.PF(n)
}

func (t *Terminal) ss3(final byte) {
	switch {
	case final >= 'P' && final <= 'S':
		t.pf(int(final-'P')+1, false)
	case final == 'M': // keypad Enter
		t.run(session.Enter)
	case cursorKeys[final] != nil:
		t.run(cursorKeys[final])
	}
}

func (t *Terminal) csi(params string, final byte) {
	t.mu.Lock()
	hist, browsing := t.options.History, t.offset > 0
	t.mu.Unlock()
	if browsing && !(final == '~' && (params == "5" || params == "6" || params == "200")) {
		return
	}
	if strings.HasPrefix(params, "<") { // SGR mouse: button;column;row
		p := numbers(params[1:])
		if final == 'M' && len(p) == 3 && p[0] == 0 {
			_ = t.s.SetCursor(p[2]-1, p[1]-1)
		}
		return
	}
	p := numbers(params)
	if p == nil {
		return
	}
	for len(p) < 3 {
		p = append(p, 0)
	}
	n, mod := p[0], p[1] // mod: 0 or 1 none, 2 shift
	if hist > 0 && final == '~' && (n == 5 || n == 6) {
		if n == 5 {
			t.Scroll(1)
		} else {
			t.Scroll(-1)
		}
		return
	}

	switch {
	case final == 'Z':
		t.run(session.BackTab)
	case final == 'u' && n == 13 && mod > 1: // modified Enter, kitty form
		t.run(session.Newline)
	case final == '~' && n == 27: // modified key, xterm form
		switch {
		case p[2] == 13:
			t.run(session.Newline)
		case p[2] == 9 && mod == 2:
			t.run(session.BackTab)
		}
	case final == '~' && n == 200:
		t.setPrefix(false)
		t.cancelCompose()
		t.mu.Lock()
		opt := t.options.Paste
		t.mu.Unlock()
		sc := t.s.Snapshot()
		t.pasteState = pasteState{paste: true, failed: browsing, left: len(sc.Cells), pasteOpts: opt, margin: sc.Cursor % sc.Cols}
	case (mod == 3 || mod == 5) && (final == 'C' || final == 'D'):
		if final == 'C' {
			t.run(session.NextWord)
		} else {
			t.run(session.PreviousWord)
		}
	case mod > 2:
	case final == '~' && fKeys[n] != 0:
		t.pf(fKeys[n], mod == 2)
	case final >= 'P' && final <= 'S' && n <= 1:
		t.pf(int(final-'P')+1, mod == 2)
	case mod == 2:
	case final == '~':
		if f := map[int]func(session) error{1: session.Home, 7: session.Home, 2: session.Insert,
			3: session.Delete, 4: session.EraseEOF, 8: session.EraseEOF}[n]; f != nil {
			t.run(f)
		}
	case cursorKeys[final] != nil && n <= 1:
		t.run(cursorKeys[final])
	}
}

// numbers parses semicolon-separated parameters; empty ones are 0. It returns
// nil if anything else is present.
func numbers(s string) []int {
	var out []int
	for f := range strings.SplitSeq(s, ";") {
		n := 0
		if f != "" {
			var err error
			if n, err = strconv.Atoi(f); err != nil {
				return nil
			}
		}
		out = append(out, n)
	}
	return out
}

// pasted enters bracketed-paste text up to the end marker. A paste only types,
// tabs and starts new lines.
func (t *Terminal) pasted(b []byte) int {
	end := bytes.Index(b, []byte(pasteEnd))
	text := b
	if end >= 0 {
		text = b[:end]
	} else {
		// Hold back a partial end marker.
		for n := min(len(b), len(pasteEnd)-1); n > 0; n-- {
			if bytes.HasPrefix([]byte(pasteEnd), b[len(b)-n:]) {
				text = b[:len(b)-n]
				break
			}
		}
	}
	used := 0
	for used < len(text) {
		if end < 0 && !utf8.FullRune(text[used:]) {
			break
		}
		r, n := utf8.DecodeRune(text[used:])
		used += n
		t.pasteRune(r)
	}
	if end >= 0 {
		t.paste = false
		return end + len(pasteEnd)
	}
	return used
}

func (t *Terminal) pasteRune(r rune) {
	cr := t.cr
	t.cr = r == '\r'
	t.mu.Lock()
	browsing := t.offset > 0
	t.mu.Unlock()
	if browsing {
		t.failed = true
	}
	if t.failed || t.left <= 0 {
		return
	}
	if unicode.Is(unicode.Zs, r) {
		r = ' '
	}
	var err error
	if (r == '\r' || r == '\n') && t.s.Snapshot().NVT {
		t.failed = true // A newline would submit a command in NVT mode.
		return
	}
	switch {
	case r == '\r', r == '\n' && !cr:
		if t.pasteOpts.KeepMargin {
			sc := t.s.Snapshot()
			err = t.s.SetCursor((sc.Cursor/sc.Cols+1)%sc.Rows, t.margin)
		} else {
			err = t.s.Newline()
		}
	case r == '\t':
		err = t.s.Tab()
	case unicode.IsPrint(r) && r != utf8.RuneError:
		if t.pasteOpts.SkipProtected {
			sc := t.s.Snapshot()
			if c := sc.Cells[sc.Cursor]; c.Protected || c.FieldStart {
				err = t.s.Right()
				break
			}
		}
		err = t.s.Type(string(r))
	default:
		return
	}
	t.left--
	t.failed = err != nil
}
