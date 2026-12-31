package kalium3270

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/kaliumsoft/Kalium3270/internal/codepage"
	"golang.org/x/text/encoding/charmap"
)

func TestCharacterSetsReply(t *testing.T) {
	for _, tc := range []struct {
		cp *charmap.Charmap
		id uint32
	}{
		{charmap.CodePage037, 0x02b90025}, {charmap.CodePage1047, 0x02b90417}, {charmap.CodePage1140, 0x02b70474},
	} {
		s := newScreen(2, tc.cp)
		reply := s.queryReply([]byte{qrCharsets})
		if len(reply) != 28 || reply[4] != qrCharsets || binary.BigEndian.Uint32(reply[17:21]) != tc.id || !bytes.Equal(reply[21:], []byte{1, 0, 0xf1, 3, 0xc3, 1, 0x36}) {
			t.Fatalf("%s: %x", tc.cp, reply)
		}
	}
	// Arbitrary user-supplied maps retain support, without a false host identity.
	s := newScreen(2, charmap.ISO8859_1)
	if got := s.queryReply([]byte{qrCharsets}); len(got) != 5 || got[4] != qrNull {
		t.Fatalf("unknown map advertised: %x", got)
	}
}

func TestGraphicCharacters(t *testing.T) {
	s := newTest(t, cat(cmdEW, 2, orderSFE, 2, xaField, 0x40, xaCharset, 0xf1,
		0xb0, 0xb2, 0x90, orderSA, xaCharset, 0xf0, "A", orderGE, 0xd3))
	if got := []rune(row0(s))[:6]; string(got) != " ⍺⍳⎕A┼" {
		t.Fatalf("field charset %q", string(got))
	}
	s.cursor = 10
	if err := s.typeText("⍺⍳┼"); err != nil {
		t.Fatal(err)
	}
	if !s.buf[10].ge || s.buf[10].ch != 0xb0 {
		t.Fatal("APL input")
	}
	wire := s.readModified(false)
	if !bytes.Contains(wire, []byte{orderGE, 0xb0, orderGE, 0xb2, orderGE, 0xd3}) {
		t.Fatalf("APL wire %x", wire)
	}
	// Every defined graphic character has a display mapping and can be entered.
	for b, r := range codepage.Graphic {
		if r == 0 {
			continue
		}
		if got := s.decode(cell{ch: byte(b), ge: true}); got != r {
			t.Fatalf("GE %x: %U != %U", b, got, r)
		}
		c, ok := s.encode(r)
		if !ok || s.decode(c) != r {
			t.Fatalf("GE round trip %U", r)
		}
	}
	// Host readback retains field character-set selection.
	s.replyMode = 1
	if !bytes.Contains(s.readBuffer(), []byte{xaCharset, 0xf1}) {
		t.Fatal("lost field charset")
	}
}

func TestAPLUnderlinedLetters(t *testing.T) {
	s := newTest(t, cat(cmdEW, 2))
	if err := s.typeText("A\u0332Z\u0332"); err != nil {
		t.Fatal(err)
	}
	sn := s.snapshot()
	if sn.Cursor != 2 || sn.Cells[0].Rune != 'A' || sn.Cells[1].Rune != 'Z' || !sn.Cells[0].Underline || !sn.Cells[1].Underline {
		t.Fatal("APL alphabetics", sn.Cells[:2])
	}
	if got := s.readModified(false); !bytes.Equal(got, cat(aidNone, appendAddress(nil, 2), orderGE, 0x41, orderGE, 0x69)) {
		t.Fatalf("APL alphabetic wire %x", got)
	}
	s = newTest(t, cat(cmdEW, 2, orderSA, xaHighlight, 0xf2, orderGE, 0x41))
	if c := s.snapshot().Cells[0]; !c.Underline || c.Highlight != HighlightReverse {
		t.Fatal("lost highlighting", c)
	}
}
