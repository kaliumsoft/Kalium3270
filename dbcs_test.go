package kalium3270

import (
	"bytes"
	"testing"

	"github.com/kaliumsoft/Kalium3270/internal/codepage"
	"golang.org/x/text/encoding/charmap"
)

func TestMixedPages(t *testing.T) {
	for _, tc := range []struct {
		id   int
		text string
		a, b byte
	}{
		{930, "日", 0x45, 0x62}, {939, "日", 0x45, 0x62}, {933, "한", 0xd0, 0x65}, {935, "中", 0x5b, 0xcf}, {937, "中", 0x4c, 0x84},
	} {
		s := newScreen(2, charmap.CodePage037)
		s.page = codepage.Mixed[tc.id]
		data := []byte{cmdEW, 2, orderSF, 0, orderIC, so, tc.a, tc.b, si, 0xc1}
		if _, err := s.apply(data); err != nil {
			t.Fatal(tc.id, err)
		}
		sc := s.snapshot()
		if sc.Cells[2].DBCS != DBCSLead || sc.Cells[3].DBCS != DBCSTrail || sc.DisplayText()[:6] != "  "+tc.text+" " {
			t.Fatal(tc.id, sc.Cells[2])
		}
		if !bytes.Equal(s.readBuffer()[5:10], data[5:]) {
			t.Fatal(tc.id, "readback")
		}
		if _, err := s.apply([]byte{cmdW, 2, orderSBA, 0x40, 0xc3, tc.b}); err != nil || s.buf[3].pair != DBCSTrail {
			t.Fatal("partial pair", err)
		}
		s.cursor = 1
		if err := s.typeText(tc.text + tc.text + "A"); err != nil {
			t.Fatal(tc.id, err)
		}
		if !bytes.Equal(s.readModified(false)[6:], []byte{so, tc.a, tc.b, tc.a, tc.b, si, 0xc1}) {
			t.Fatalf("%d: %x", tc.id, s.readModified(false))
		}
		s.cursor = 6
		if err := s.backspace(); err != nil {
			t.Fatal(err)
		}
		if err := s.pairs(); err != nil {
			t.Fatal(err)
		}
		before := s.snapshot().Text()
		if _, err := s.apply([]byte{cmdEW, 2, so, tc.a, si}); err == nil || s.snapshot().Text() != before {
			t.Fatal("invalid shift sequence committed")
		}
		if _, err := s.apply([]byte{cmdEW, 2, orderSFE, 2, xaField, faDisplay, xaCharset, 0xf8, tc.a, tc.b, orderSF, 0}); err != nil || s.snapshot().Cells[1].Rune != ' ' {
			t.Fatal("hidden", err)
		}
		if _, err := s.apply([]byte{cmdEW, 2, orderSFE, 2, xaField, 0, xaCharset, 0xf8, orderIC, 0, 0, 0, 0, orderSF, faProtected}); err != nil {
			t.Fatal("fixed", err)
		}
		if err := s.typeText(tc.text + tc.text); err != nil || s.snapshot().At(0, 3).Rune != []rune(tc.text)[0] {
			t.Fatal(tc.id, err)
		}
		if _, err := s.apply([]byte{cmdEW, 2, orderSBA, 0xc1, 0x4e, so, tc.a, tc.b, si}); err != nil || s.snapshot().At(0, 79).DBCS != DBCSLead || s.snapshot().At(1, 0).DBCS != DBCSTrail {
			t.Fatal("wrap", err)
		}
		if _, err := s.apply([]byte{cmdEW, 2, orderSF, 0, orderIC, 0, 0, 0, orderSF, faProtected}); err != nil {
			t.Fatal(err)
		}
		if err := s.typeText(tc.text); err != ErrOverflow || s.buf[1].ch != 0 || !s.buf[4].isFA {
			t.Fatal("overflow", err)
		}
	}
}
