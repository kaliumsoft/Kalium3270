package vt

import (
	"bytes"
	"testing"

	k "github.com/kaliumsoft/Kalium3270"
)

func TestHistoryAndMaps(t *testing.T) {
	r := &recorder{ended: make(chan struct{})}
	term := newTerminal(r, 25, 80)
	if err := term.Configure(Options{History: 1, Compose: map[[2]rune]rune{{'a', 'b'}: 'X'}, Keymap: map[rune]func(*k.Session) error{'t': nil}}); err != nil {
		t.Fatal(err)
	}
	term.Write([]byte("\x1boab"))
	a := r.Snapshot()
	a.Cells[0].Rune = 'A'
	term.frame(a)
	term.frame(r.Snapshot())
	term.Scroll(1)
	term.Write([]byte("X\r\x1b[<0;5;1M"))
	if r.calls() != "T(X)" {
		t.Fatal(r.calls())
	}
	sc := term.Capture()
	sc.Cells[0].Rune = 'Z'
	var b bytes.Buffer
	if err := term.PrintText(&b); err != nil || b.Bytes()[0] != 'A' {
		t.Fatal(err)
	}
	term.Live()
	term.Write([]byte("\x1b[200~\x1bt\x1b[201~"))
	if r.calls() != "T(X) T(t)" {
		t.Fatal(r.calls())
	}
}
