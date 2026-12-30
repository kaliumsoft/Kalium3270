package vt

import (
	"context"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	kalium3270 "github.com/kaliumsoft/Kalium3270"
)

// recorder is a session that logs the actions.
type recorder struct {
	mu    sync.Mutex
	log   []string
	fail  string // Type of this text returns an error
	nvt   bool
	ended chan struct{}
}

func (r *recorder) add(f string, a ...any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.log = append(r.log, fmt.Sprintf(f, a...))
	return nil
}

func (r *recorder) calls() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.log, " ")
}

func (r *recorder) Snapshot() kalium3270.Screen {
	return kalium3270.Screen{Rows: 24, Cols: 80, NVT: r.nvt, Cells: make([]kalium3270.Cell, 1920)}
}
func (r *recorder) Updates() <-chan struct{} { return nil }
func (r *recorder) Done() <-chan struct{}    { return r.ended }
func (r *recorder) Err() error               { return nil }
func (r *recorder) Close() error             { close(r.ended); return nil }
func (r *recorder) Model() int               { return 2 }
func (r *recorder) LUName() string           { return "" }
func (r *recorder) Type(s string) error {
	r.add("T(%s)", s)
	if s == r.fail {
		return kalium3270.ErrProtected
	}
	return nil
}
func (r *recorder) SetCursor(a, b int) error { return r.add("Cursor(%d,%d)", a, b) }
func (r *recorder) Backspace() error         { return r.add("Backspace") }
func (r *recorder) Delete() error            { return r.add("Delete") }
func (r *recorder) EraseEOF() error          { return r.add("EraseEOF") }
func (r *recorder) EraseInput() error        { return r.add("EraseInput") }
func (r *recorder) Insert() error            { return r.add("Insert") }
func (r *recorder) Newline() error           { return r.add("Newline") }
func (r *recorder) Tab() error               { return r.add("Tab") }
func (r *recorder) BackTab() error           { return r.add("BackTab") }
func (r *recorder) Home() error              { return r.add("Home") }
func (r *recorder) Up() error                { return r.add("Up") }
func (r *recorder) Down() error              { return r.add("Down") }
func (r *recorder) Left() error              { return r.add("Left") }
func (r *recorder) Right() error             { return r.add("Right") }
func (r *recorder) Reset() error             { return r.add("Reset") }
func (r *recorder) Enter() error             { return r.add("Enter") }
func (r *recorder) Clear() error             { return r.add("Clear") }
func (r *recorder) PF(n int) error           { return r.add("PF%d", n) }
func (r *recorder) PA(n int) error           { return r.add("PA%d", n) }
func (r *recorder) Attn() error              { return r.add("Attn") }
func (r *recorder) SysReq() error            { return r.add("SysReq") }

func (r *recorder) Dup() error          { return r.add("Dup") }
func (r *recorder) FieldMark() error    { return r.add("FieldMark") }
func (r *recorder) CursorSelect() error { return r.add("CursorSelect") }
func (r *recorder) NextWord() error     { return r.add("NextWord") }
func (r *recorder) PreviousWord() error { return r.add("PreviousWord") }
func (r *recorder) DeleteWord() error   { return r.add("DeleteWord") }

func TestKeys(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"aé€", "T(a) T(é) T(€)"},
		{"\x1bd\x1bf\x1bl\x1bb\x1bw\x1bx\x17", "Dup FieldMark CursorSelect PreviousWord NextWord DeleteWord DeleteWord"},
		{"\x1b[1;5C\x1b[1;5D", "NextWord PreviousWord"},
		{"\x1bo'e\x01o\"u\x1bo<<", "T(é) T(ü) T(«)"},
		{"\r\n\x1b[27;5;13~\x1b[13;5u", "Enter Newline Newline Newline"},
		{"\t\x1b[Z\x7f\x08", "Tab BackTab Backspace Backspace"},
		{"\x1b[A\x1b[B\x1b[C\x1b[D\x1bOA", "Up Down Right Left Up"},
		{"\x1b[H\x1b[1~\x1b[F\x1b[4~\x1b[3~\x1b[2~", "Home Home EraseEOF EraseEOF Delete Insert"},
		{"\x1bOP\x1bOS\x1b[15~\x1b[24~", "PF1 PF4 PF5 PF12"},
		{"\x1b[1;2P\x1b[13;2~\x1b[24;2~", "PF13 PF15 PF24"},
		{"\x01\x1bOP\x01\x1b[24~\x1bOP", "PF13 PF24 PF1"},
		{"\x1b1\x1b2\x1b3\x1ba\x1bc\x1be\x1bi\x1bn\x1br\x1bs", "PA1 PA2 PA3 Attn Clear EraseInput Insert Newline Reset SysReq"},
		{"\x011\x01c\x01zq\x01\x01q", "PA1 Clear T(q) T(q)"},
		{"\x1b\r\x1b\x1bOP", "Reset Enter Reset PF1"},
		{"\x1b[<0;5;3M\x1b[<0;5;3m\x1b[<2;1;1M\x1b[<64;1;1M", "Cursor(2,4)"},
		// Unknown sequences and controls are ignored, never typed.
		{"\x1b[5~\x1b[1;5A\x1b[15;5~\x1b[?62;22c\x1b[I\x1b]11;rgb:0/0/0\a\x1bP1$r\x1b\\\x1bz\x02\x00\xff", ""},
		{"\x1b[200~a\r\nb\nc\td\r\x1b[31m\x03e\x1b[201~\r", "T(a) Newline T(b) Newline T(c) Tab T(d) Newline T([) T(3) T(1) T(m) T(e) Enter"},
	} {
		for _, chunk := range []int{len(tc.in), 1, 3} {
			r := &recorder{ended: make(chan struct{})}
			term := newTerminal(r, 24, 80)
			for part := range slices.Chunk([]byte(tc.in), chunk) {
				term.Write(part)
			}
			if got := r.calls(); got != tc.want {
				t.Errorf("%q in chunks of %d: %s, want %s", tc.in, chunk, got, tc.want)
			}
		}
	}
}

func TestLoneEsc(t *testing.T) {
	r := &recorder{ended: make(chan struct{})}
	term := newTerminal(r, 24, 80)
	term.Write([]byte{0x1b})
	deadline := time.Now().Add(5 * time.Second)
	for r.calls() != "Reset" {
		if time.Now().After(deadline) {
			t.Fatal("no Reset:", r.calls())
		}
		time.Sleep(time.Millisecond)
	}
}

func TestPasteStops(t *testing.T) {
	r := &recorder{ended: make(chan struct{}), fail: "b"}
	term := newTerminal(r, 24, 80)
	term.Write([]byte("\x1b[200~abc\nd\x1b[201~z"))
	if got := r.calls(); got != "T(a) T(b) T(z)" {
		t.Error(got)
	}
	r.log = nil
	term.Write([]byte("\x1b[200~" + strings.Repeat("x", 5000) + "\x1b[201~"))
	if len(r.log) != 1920 {
		t.Error("paste not capped:", len(r.log))
	}
}

func TestNVTPasteDoesNotSubmit(t *testing.T) {
	r := &recorder{ended: make(chan struct{}), nvt: true}
	term := newTerminal(r, 24, 80)
	term.Write([]byte("\x1b[200~first\r\nsecond\x1b[201~"))
	if got := r.calls(); got != "T(f) T(i) T(r) T(s) T(t)" {
		t.Fatal(got)
	}
}

func TestCompose(t *testing.T) {
	r := &recorder{ended: make(chan struct{}), fail: "é"}
	term := newTerminal(r, 24, 80)
	term.Compose()
	if status := term.status(r.Snapshot(), false); !strings.Contains(status, "COMPOSE") {
		t.Fatal(status)
	}
	term.Write([]byte("'e"))
	if status := term.status(r.Snapshot(), false); !strings.Contains(status, "X CHARACTER") {
		t.Fatal(status)
	}
	term.Compose()
	term.Write([]byte("zz"))
	if got := r.calls(); got != "T(é)" {
		t.Fatal("invalid pair typed", got)
	}
	term.Compose()
	term.Write([]byte("'\x1b\rx"))
	if got := r.calls(); got != "T(é) Reset Enter T(x)" {
		t.Fatal("cancel", got)
	}
	if status := term.status(r.Snapshot(), false); strings.Contains(status, "COMPOSE") || strings.Contains(status, "X CHARACTER") {
		t.Fatal(status)
	}
}

func TestTransferKey(t *testing.T) {
	r := &recorder{ended: make(chan struct{})}
	term := newTerminal(r, 24, 80)
	called := 0
	term.SetTransferHandler(func() { called++ })
	term.Write([]byte("\x01t\x1bt"))
	if called != 2 {
		t.Fatal("transfer binding", called)
	}
	term.Write([]byte("\x1b[200~\x01t\x1b[201~"))
	if called != 2 {
		t.Fatal("paste invoked transfer")
	}
}

// fakeHost speaks classic TN3270: it draws one screen, then answers nothing.
func fakeHost(t *testing.T) *kalium3270.Session {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		t.Cleanup(func() { c.Close() })
		c.Write([]byte{255, 253, 24, 255, 250, 24, 1, 255, 240,
			255, 253, 25, 255, 251, 25, 255, 253, 0, 255, 251, 0,
			0xf5, 0x06, // Erase/Write, restore and alarm
			0x1d, 0x60, 0xc8, 0xc9, // protected "HI"
			0x1d, 0x40, 0x13, // input field, cursor
			255, 239})
		io.Copy(io.Discard, c)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := kalium3270.Dial(ctx, kalium3270.Config{Address: l.Addr().String()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// readUntil reads until the output contains want.
func readUntil(t *testing.T, r io.Reader, want string) string {
	t.Helper()
	var all []byte
	p := make([]byte, 100)
	for !strings.Contains(string(all), want) {
		n, err := r.Read(p)
		all = append(all, p[:n]...)
		if err != nil {
			t.Fatalf("%v before %q in %q", err, want, all)
		}
	}
	return string(all)
}

func TestRender(t *testing.T) {
	term := New(fakeHost(t), 30, 100)
	out := readUntil(t, term, "\a")
	for _, want := range []string{
		setup, "\x1b[?2026h",
		"\x1b[1;1H\x1b[0;94;40m HI\x1b[0;92;40m ", // protected blue, then input green
		"\x1b[25;1H\x1b[0;40m3270-2", "01/005", "\x1b[1;5H\x1b[?25h\x1b[?2026l\a",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q", want)
		}
	}

	term.Write([]byte("ok"))
	readUntil(t, term, " ok ")

	term.Resize(1, 3) // clipped: no status line, cursor hidden, nothing past column 3
	out = readUntil(t, term, "\x1b[?2026l")
	for !strings.HasSuffix(out, "\x1b[?25l\x1b[1;1H\x1b[0;94;40m HI\x1b[0;40m\x1b[?2026l") {
		out = readUntil(t, term, "\x1b[?2026l")
	}

	go term.Close()
	rest, err := io.ReadAll(term)
	if err != nil || !strings.HasSuffix(string(rest), teardown) {
		t.Errorf("close: %v %q", err, rest)
	}
	if err := term.Wait(); err != nil {
		t.Error(err)
	}
	if _, err := term.Write([]byte("x")); err == nil {
		t.Error("write after close")
	}
}
