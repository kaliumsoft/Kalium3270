package kalium3270

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestSpecialKeys(t *testing.T) {
	s := newTest(t, form())
	if err := s.special(0x1c, true); err != nil || s.cursor != 21 || s.buf[11].ch != 0x1c || s.buf[10].fa&faMDT == 0 {
		t.Fatal("Dup", err, s.cursor)
	}
	if err := s.special(0x1e, false); !errors.Is(err, ErrNumeric) || s.lock != LockNumeric {
		t.Fatal("numeric", err)
	}
	s.lock, s.cursor = Unlocked, 31
	if err := s.special(0x1e, false); err != nil || s.cursor != 32 || s.buf[31].ch != 0x1e {
		t.Fatal("FieldMark", err)
	}
	out := s.readModified(false)
	if !bytes.Contains(out, cat(sba(11), 0x1c)) || !bytes.Contains(out, cat(sba(31), 0x1e)) {
		t.Fatalf("special wire %x", out)
	}
	s.lock, s.cursor = Unlocked, 1
	if err := s.special(0x1c, true); !errors.Is(err, ErrProtected) {
		t.Fatal("protected", err)
	}
	s = newTest(t, form())
	s.cursor, s.insert = 11, true
	s.typeText("123456789")
	s.cursor = 11
	if err := s.special(0x1e, false); !errors.Is(err, ErrOverflow) {
		t.Fatal("insert overflow", err)
	}
	s = newTest(t, cat(cmdEW, 2, sba(1918), orderSF, 0x40))
	s.cursor = 1919
	if err := s.special(0x1e, false); err != nil || s.cursor != 0 {
		t.Fatal("wrapped field", err, s.cursor)
	}
}

func TestCursorSelect(t *testing.T) {
	for _, tc := range []struct {
		designator byte
		want       byte
		modified   bool
		aid        byte
	}{
		{0x6f, 0x6e, true, 0}, {0x6e, 0x6f, false, 0}, {0x40, 0x40, true, 0x7e}, {0, 0, true, 0x7e}, {0x50, 0x50, true, aidEnter},
	} {
		s := newTest(t, cat(cmdEW, 2, orderSF, 0x64, int(tc.designator), "LABEL"))
		s.cursor = 3
		out, err := s.cursorSelect()
		if err != nil || s.buf[1].ch != tc.want || (s.buf[0].fa&faMDT != 0) != tc.modified {
			t.Fatalf("%x: %v", tc.designator, err)
		}
		if tc.aid == aidSelect && len(out) != 6 {
			t.Fatalf("Select sent data: %x", out)
		}
		if tc.aid != 0 && (len(out) < 3 || out[0] != tc.aid || s.lock != LockSystem) {
			t.Fatalf("select AID %x", out)
		}
	}
	s := newTest(t, form())
	if _, err := s.cursorSelect(); !errors.Is(err, ErrNotSupported) {
		t.Fatal("nonselectable", err)
	}
}

func TestWordKeys(t *testing.T) {
	s := newTest(t, cat(cmdEW, 2, orderSF, 0x40, "one two  three", sba(30), orderSF, 0x60, "label"))
	s.cursor = 1
	s.word(1)
	if s.cursor != 5 {
		t.Fatal("next", s.cursor)
	}
	s.word(1)
	if s.cursor != 10 {
		t.Fatal("next", s.cursor)
	}
	s.word(-1)
	if s.cursor != 5 {
		t.Fatal("previous", s.cursor)
	}
	s.cursor = 10
	if err := s.deleteWord(); err != nil || s.cursor != 5 || !strings.HasPrefix(row0(s), " one three") {
		t.Fatal("delete word", err, s.cursor, row0(s))
	}
	s.cursor = 1
	s.word(-1)
	if s.cursor != 5 {
		t.Fatal("wrap previous", s.cursor)
	}
	s = newTest(t, cat(cmdEW, 2, orderSF, 0x60, "protected"))
	s.cursor = 2
	s.word(1)
	if s.cursor != 2 {
		t.Fatal("no words")
	}
}

func TestTypeahead(t *testing.T) {
	s := &Session{screen: newTest(t, form()), typeahead: true, updates: make(chan struct{}, 1)}
	s.screen.lock = LockSystem
	if err := s.Type("bob"); err != nil {
		t.Fatal(err)
	}
	if err := s.Dup(); err != nil {
		t.Fatal(err)
	}
	if s.screen.buf[11].ch != 0 || len(s.keys) != 2 {
		t.Fatal("ran while locked")
	}
	s.screen.lock = Unlocked
	s.wmu.Lock()
	err := s.drainKeys()
	s.wmu.Unlock()
	if err != nil || s.screen.cursor != 21 || s.screen.buf[14].ch != 0x1c || len(s.keys) != 0 {
		t.Fatal("drain", err)
	}
	s.screen.lock = LockSystem
	s.Type("discard")
	s.Reset()
	if len(s.keys) != 0 || s.keyBytes != 0 || s.screen.lock != Unlocked {
		t.Fatal("Reset did not flush")
	}
	s.screen.lock = LockSystem
	if err := s.Type(strings.Repeat("x", 64<<10)); !errors.Is(err, ErrOverflow) || len(s.keys) != 0 {
		t.Fatal("unbounded queue", err)
	}
	s.typeahead = false
	s.screen.lock = LockSystem
	if err := s.Type("x"); !errors.Is(err, ErrLocked) {
		t.Fatal("default contract", err)
	}
}

func TestTypeaheadWire(t *testing.T) {
	queued := make(chan struct{})
	conn, done := pipe(t, func(h *host) {
		negotiateClassic(h)
		h.send(form(), eor)
		h.expect(aidEnter, appendAddress(nil, 11), eor)
		<-queued
		h.send(form(), eor)
		h.expect(aidEnter, appendAddress(nil, 13), sba(11), "ok", eor)
		io.Copy(io.Discard, h.r)
	})
	s, err := Dial(context.Background(), Config{Conn: conn, Typeahead: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	waitFor(t, s, func(sc Screen) bool { return sc.Formatted && sc.Lock == Unlocked })
	if err := errors.Join(s.Enter(), s.Type("ok"), s.Enter()); err != nil {
		t.Fatal(err)
	}
	close(queued)
	waitFor(t, s, func(sc Screen) bool { return strings.Contains(sc.Text(), "ok") && sc.Lock == LockSystem })
	s.Close()
	<-done
}

func TestTypeaheadInputError(t *testing.T) {
	s := &Session{screen: newTest(t, form()), typeahead: true, updates: make(chan struct{}, 1)}
	s.screen.lock = LockSystem
	s.Type("日")
	s.Type("must not run")
	s.screen.lock = Unlocked
	s.wmu.Lock()
	err := s.drainKeys()
	s.wmu.Unlock()
	if err != nil || len(s.keys) != 0 || s.screen.lock != LockInput || s.screen.buf[11].ch != 0 {
		t.Fatal("queued input error", err)
	}
	s.Reset()
	if err := s.Type("ok"); err != nil {
		t.Fatal(err)
	}
}
