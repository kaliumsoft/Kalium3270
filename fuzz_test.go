package kalium3270

import (
	"testing"
	"unicode"

	"golang.org/x/text/encoding/charmap"
)

func FuzzDataStream(f *testing.F) {
	f.Add(form(), []byte{cmdRB})
	f.Add(cat(cmdEWA, 0xc7, orderSFE, 1, xaField, 0x40, orderRA, 0x40, 0x40, orderGE, 0xa2, orderPT, orderEUA, 0x40, 0xc1), []byte{cmdRMA})
	f.Add([]byte{cmdWSF, 0, 5, 1, 0xff, 2, 0, 6, 9, 0, 2, 0x42, 0, 0, 0x40, 0, cmdW, 2, orderSA, 0x43, 0xf1, 0xc1}, []byte{cmdRM})
	f.Fuzz(func(t *testing.T, a, b []byte) {
		s := newScreen(5, charmap.CodePage037)
		s.nullSpace = len(a) > 0 && a[0]&1 != 0
		s.apply(a)
		s.lock = Unlocked
		s.insert = true
		s.typeText("1a")
		s.newline()
		s.delete()
		s.backspace()
		s.eraseEOF()
		s.tab()
		s.backTab()
		s.apply(b)
		s.bind(a)
		s.special(0x1c, true)
		s.special(0x1e, false)
		s.cursorSelect()
		s.word(1)
		s.word(-1)
		s.deleteWord()
		s.writeSSCP(b)
		s.writeNVT(b)
		s.apply(a)
		s.readBuffer()
		s.readModified(true)
		sn := s.snapshot()
		if len(sn.Cells) != sn.Rows*sn.Cols || sn.Cursor < 0 || sn.Cursor >= len(sn.Cells) {
			t.Fatalf("bad screen %dx%d cursor %d", sn.Rows, sn.Cols, sn.Cursor)
		}
		for _, c := range sn.Cells {
			if unicode.IsControl(c.Rune) {
				t.Fatalf("control rune %q", c.Rune)
			}
		}
	})
}
