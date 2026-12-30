package kalium3270

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"

	"golang.org/x/text/encoding/charmap"
)

func ebc(s string) []byte {
	b, err := charmap.CodePage037.NewEncoder().Bytes([]byte(s))
	if err != nil {
		panic(err)
	}
	return b
}

func cat(parts ...any) (out []byte) {
	for _, p := range parts {
		switch v := p.(type) {
		case int:
			out = append(out, byte(v))
		case string:
			out = append(out, ebc(v)...)
		case []byte:
			out = append(out, v...)
		}
	}
	return out
}

func sba(p int) []byte { return appendAddress([]byte{orderSBA}, p) }

// form is an 80x24 screen: protected label, input at 11, numeric input at 21,
// autoskip stop at 26, hidden input at 31.
func form() []byte {
	return cat(cmdEW, 0x02,
		orderSF, 0x60, "USER", sba(10), orderSF, 0x40, orderIC,
		sba(20), orderSF, 0x50, sba(25), orderSF, 0xf0,
		sba(30), orderSF, 0x4c, "SECRET", sba(40), orderSF, 0x60)
}

func newTest(t *testing.T, rec []byte) *screen {
	t.Helper()
	s := newScreen(2, charmap.CodePage037)
	if _, err := s.apply(rec); err != nil {
		t.Fatal(err)
	}
	return s
}

func row0(s *screen) string { return strings.SplitN(s.snapshot().Text(), "\n", 2)[0] }

func TestAddress(t *testing.T) {
	for _, tc := range []struct {
		p    int
		want []byte
	}{
		{0, []byte{0x40, 0x40}}, {80, []byte{0xc1, 0x50}}, {1919, []byte{0x5d, 0x7f}},
		{3563, []byte{code6[3563>>6], code6[3563&0x3f]}}, {4096, []byte{0x10, 0x00}}, {16383, []byte{0x3f, 0xff}},
	} {
		got := appendAddress(nil, tc.p)
		if !bytes.Equal(got, tc.want) || decodeAddress(got[0], got[1]) != tc.p {
			t.Errorf("address %d: %x, want %x", tc.p, got, tc.want)
		}
	}
	if decodeAddress(0x00, 0x50) != 80 {
		t.Error("14-bit decode")
	}
}

func TestOrders(t *testing.T) {
	for _, tc := range []struct {
		name string
		rec  []byte
		want string // prefix of row 0
	}{
		{"sba", cat(cmdEW, 0, sba(2), "AB"), "  AB "},
		{"sf", cat(cmdEW, 0, orderSF, 0x60, "AB"), " AB "},
		{"ra", cat(cmdEW, 0, orderRA, appendAddress(nil, 4), "-", "X"), "----X "},
		{"ra ge", cat(cmdEW, 0, orderRA, appendAddress(nil, 3), orderGE, 0xa2), "─── "},
		{"ge", cat(cmdEW, 0, orderGE, 0xc5, orderGE, 0xd5), "┌┐ "},
		{"eua", cat(cmdEW, 0, "ABCDE", sba(1), orderEUA, appendAddress(nil, 3)), "A  DE "},
		{"eua keeps protected", cat(cmdEW, 0, orderSF, 0x60, "AB", sba(5), orderSF, 0x40, "CD", sba(0), orderEUA, appendAddress(nil, 0)), " AB     "},
		{"pt", cat(cmdEW, 0, orderSF, 0x60, sba(5), orderSF, 0x40, sba(0), orderPT, "Z"), "      Z "},
		{"pt nulls rest", cat(cmdEW, 0, orderSF, 0x40, "ABCD", sba(6), orderSF, 0x40, sba(1), "X", orderPT, "Z"), " X     Z "},
		{"sa mf sfe", cat(cmdEW, 0, orderSFE, 2, xaField, 0x60, xaForeground, 0xf2, orderSA, xaHighlight, 0xf4, "A", sba(0), orderMF, 1, xaForeground, 0xf4, "Q"), " Q "},
		{"control chars", cat(cmdEW, 0, 0x04, 0x15, 0xff, 0x1c, 0x1e), "   *; "},
		{"non-SNA code", cat(cmdEWLocal, 0, "OK"), "OK "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTest(t, tc.rec)
			if got := row0(s); !strings.HasPrefix(got, tc.want) {
				t.Errorf("row 0 = %q, want prefix %q", got, tc.want)
			}
		})
	}
}

func TestAttributes(t *testing.T) {
	s := newTest(t, cat(cmdEW, 0x06, orderSFE, 3, xaField, 0x7c, xaForeground, 0xf2, xaHighlight, 0xf2, "PW",
		sba(10), orderSF, 0x60, orderSA, xaForeground, 0xf4, "G", orderSA, xaAll, 0, "D"))
	sn := s.snapshot()
	c := sn.Cells[1]
	if !sn.Formatted || !c.Hidden || !c.Protected || !c.Numeric || c.Rune != ' ' || c.Color != ColorRed || c.Highlight != HighlightReverse {
		t.Errorf("hidden cell %+v", c)
	}
	if sn.At(0, 11).Color != ColorGreen || sn.At(0, 12).Color != ColorDefault || sn.Alarms != 1 || sn.Lock != Unlocked {
		t.Errorf("cells %+v %+v alarms %d", sn.At(0, 11), sn.At(0, 12), sn.Alarms)
	}
}

func TestSizes(t *testing.T) {
	s := newScreen(5, charmap.CodePage037)
	s.apply(cat(cmdEWA, 2))
	if s.rows != 27 || s.cols != 132 {
		t.Errorf("alternate %dx%d", s.rows, s.cols)
	}
	s.apply(cat(cmdEW, 2))
	if s.rows != 24 || s.cols != 80 {
		t.Errorf("default %dx%d", s.rows, s.cols)
	}
}

func TestInvalid(t *testing.T) {
	for _, rec := range [][]byte{
		{0x99}, {cmdW, 0, orderSBA, 0x40}, {cmdW, 0, orderSBA, 0x3f, 0xff}, {cmdW, 0, orderSFE, 9, 1},
		{cmdW, 0, orderRA, 0x40, 0x40}, {cmdW, 0, orderGE}, {cmdW, 0, orderMF, 0},
		{cmdWSF, 0, 9, 1}, {cmdWSF, 0, 5, sfOutbound3270, 0, cmdWSF},
	} {
		s := newScreen(2, charmap.CodePage037)
		if _, err := s.apply(rec); !errors.Is(err, errData) {
			t.Errorf("%x: %v", rec, err)
		}
	}
}

func TestReadModified(t *testing.T) {
	s := newTest(t, form())
	if err := s.typeText("bob"); err != nil {
		t.Fatal(err)
	}
	out, err := s.attention(aidEnter)
	want := cat(aidEnter, appendAddress(nil, 14), sba(11), "bob")
	if err != nil || !bytes.Equal(out, want) {
		t.Fatalf("enter %x %v, want %x", out, err, want)
	}
	if _, err := s.attention(aidEnter); !errors.Is(err, ErrLocked) {
		t.Error("second AID:", err)
	}
	if got, _ := s.apply([]byte{cmdRM}); !bytes.Equal(got, want) {
		t.Errorf("RM %x", got)
	}
	s.apply(cat(cmdW, 2))
	if out, _ = s.attention(aidPA1); !bytes.Equal(out, []byte{aidPA1}) {
		t.Errorf("PA1 %x", out)
	}
	if got, _ := s.apply([]byte{cmdRMA}); !bytes.Equal(got[3:], want[3:]) {
		t.Errorf("RMA %x", got)
	}

	// A field wrapping past the end is sent whole.
	s = newTest(t, cat(cmdEW, 2, sba(1918), orderSF, 0xc1, "AB"))
	out, _ = s.attention(aidEnter)
	if want := cat(aidEnter, 0x40, 0x40, sba(1919), "AB"); !bytes.Equal(out, want) {
		t.Errorf("wrap %x, want %x", out, want)
	}

	// Unformatted: all non-null data, no SBA.
	s = newTest(t, cat(cmdEW, 2, sba(5), "HI"))
	out, _ = s.attention(aidEnter)
	if want := cat(aidEnter, 0x40, 0x40, "HI"); !bytes.Equal(out, want) {
		t.Errorf("unformatted %x", out)
	}
}

func TestReadBuffer(t *testing.T) {
	s := newTest(t, cat(cmdEW, 2, orderSFE, 2, xaField, 0x60, xaForeground, 0xf2, "A", orderGE, 0xa2))
	got, _ := s.apply([]byte{cmdRB})
	if want := cat(aidNone, 0x40, 0x40, orderSF, 0x60, "A", orderGE, 0xa2, 0); !bytes.HasPrefix(got, want) || len(got) != 3+1920+2 {
		t.Errorf("field mode %x len %d", got[:12], len(got))
	}
	s.apply(cat(cmdWSF, 0, 5, sfSetReplyMode, 0, 1))
	got, _ = s.apply([]byte{cmdRB})
	if want := cat(aidNone, 0x40, 0x40, orderSFE, 2, xaField, 0x60, xaForeground, 0xf2); !bytes.HasPrefix(got, want) {
		t.Errorf("extended mode %x", got[:12])
	}
	s.apply(cat(cmdW, 2, sba(1), orderSA, xaForeground, 0xf4, "A"))
	s.apply(cat(cmdWSF, 0, 6, sfSetReplyMode, 0, 2, xaForeground))
	got, _ = s.apply([]byte{cmdRB})
	if !bytes.Contains(got, cat(orderSA, xaForeground, 0xf4, "A")) {
		t.Errorf("char mode %x", got[:16])
	}
}

func TestQuery(t *testing.T) {
	s := newScreen(5, charmap.CodePage037)
	codes := func(rec []byte) (out []byte) {
		r, err := s.apply(rec)
		if err != nil || len(r) == 0 || r[0] != aidSF {
			t.Fatalf("%x %v", r, err)
		}
		for r = r[1:]; len(r) > 0; r = r[int(r[0])<<8|int(r[1]):] {
			out = append(out, r[3])
		}
		return out
	}
	if got := codes([]byte{cmdWSF, 0, 5, 1, 0xff, 2}); !slices.Equal(got, []byte{0x80, 0x81, 0x84, 0x85, 0x86, 0x87, 0x88, 0x8a, 0x8c, 0x95, 0xa6}) {
		t.Errorf("query %x", got)
	}
	if got := codes([]byte{cmdWSFLocal, 0, 7, 1, 0xff, 3, 0, 0x86}); !slices.Equal(got, []byte{0x86}) {
		t.Errorf("query list %x", got)
	}
	if got := codes([]byte{cmdWSF, 0, 7, 1, 0xff, 3, 0, 0x99}); !slices.Equal(got, []byte{0xff}) {
		t.Errorf("null reply %x", got)
	}
	if _, err := s.apply([]byte{cmdWSF, 0, 0, sfOutbound3270, 0, cmdEW, 2, 0xc1}); err != nil || row0(s)[:1] != "A" {
		t.Error("outbound 3270DS", err)
	}
}

func TestEditing(t *testing.T) {
	s := newTest(t, form())
	is := func(step string, cursor int) {
		t.Helper()
		if s.cursor != cursor {
			t.Errorf("%s: cursor %d, want %d", step, s.cursor, cursor)
		}
	}
	is("IC", 11)
	s.tab()
	is("tab", 21)
	s.tab()
	is("tab", 31)
	s.tab()
	is("tab wrap", 11)
	s.backTab()
	is("backtab wrap", 31)
	s.move(2)
	s.backTab()
	is("backtab to field start", 31)
	s.home()
	is("home", 11)

	s.typeText("abcd")
	s.move(-3)
	s.delete()
	if got := row0(s)[11:15]; got != "acd " {
		t.Errorf("delete %q", got)
	}
	s.backspace()
	is("backspace", 11)
	s.backspace()
	is("backspace at field start", 11)
	s.move(1)
	s.eraseEOF()
	if got := row0(s)[11:15]; got != "c   " {
		t.Errorf("erase EOF %q", got)
	}

	s.setCursor(0, 1)
	if err := s.typeText("x"); !errors.Is(err, ErrProtected) || s.lock != LockProtected {
		t.Error("protected:", err)
	}
	if err := s.typeText("x"); !errors.Is(err, ErrLocked) {
		t.Error("locked:", err)
	}
	s.lock = Unlocked
	s.setCursor(0, 21)
	if err := s.typeText("1x"); !errors.Is(err, ErrNumeric) || s.lock != LockNumeric {
		t.Error("numeric:", err)
	}
	s.lock = Unlocked
	if err := s.typeText("234"); err != nil {
		t.Fatal(err)
	}
	is("autoskip", 31)
	if err := s.typeText("日"); !errors.Is(err, ErrUnmappable) || s.lock != Unlocked {
		t.Error("unmappable:", err)
	}
	if !s.snapshot().Cells[11].Modified {
		t.Error("MDT not set")
	}
	if err := s.setCursor(24, 0); !errors.Is(err, ErrRange) {
		t.Error("range:", err)
	}

	s.eraseInput()
	if c := s.snapshot().Cells[11]; c.Modified || c.Rune != ' ' || row0(s)[1:5] != "USER" {
		t.Errorf("erase input %+v %q", c, row0(s))
	}
	s.typeText("zz")
	s.apply([]byte{cmdEAU})
	if row0(s)[11:13] != "  " || s.cursor != 11 {
		t.Error("EAU")
	}
	s.typeText("q")
	s.apply(cat(cmdW, 0x01))
	if s.snapshot().Cells[11].Modified {
		t.Error("WCC reset MDT")
	}
}

func TestInsert(t *testing.T) {
	s := newTest(t, form())
	s.typeText("ac")
	s.move(-1)
	s.insert = true
	if err := s.typeText("b"); err != nil || row0(s)[11:15] != "abc " || s.cursor != 13 {
		t.Errorf("insert %v %q %d", err, row0(s)[11:15], s.cursor)
	}
	if err := s.typeText("defghi"); err != nil { // field 11..19 is now full
		t.Fatal(err)
	}
	s.setCursor(0, 11)
	if err := s.typeText("x"); !errors.Is(err, ErrOverflow) || s.lock != LockOverflow || row0(s)[11:20] != "abdefghic" {
		t.Errorf("overflow %v %q", err, row0(s))
	}
}

func TestNewline(t *testing.T) {
	s := newTest(t, cat(cmdEW, 2, orderSF, 0x40, sba(80), orderSF, 0x60, "label", orderSF, 0x40, sba(200), orderSF, 0x60))
	s.newline()
	if s.cursor != 87 {
		t.Error("to input after label:", s.cursor)
	}
	s.newline()
	if s.cursor != 160 {
		t.Error("to row start:", s.cursor)
	}
	s = newTest(t, cat(cmdEW, 2))
	s.setCursor(23, 5)
	s.newline()
	if s.cursor != 0 {
		t.Error("unformatted wrap:", s.cursor)
	}
}
