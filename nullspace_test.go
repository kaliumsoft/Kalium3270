package kalium3270

import (
	"bytes"
	"errors"
	"testing"
)

func TestNullSpace(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		s := newTest(t, cat(cmdEW, 2, orderSF, 0x40, sba(4), "X", sba(10), orderSF, 0x60))
		s.nullSpace = enabled
		s.cursor = 4
		s.typeText("Y")
		out := s.readModified(false)
		want := cat(aidNone, appendAddress(nil, 5), sba(1))
		if enabled {
			want = append(want, 0x40, 0x40, 0x40)
		}
		want = append(want, ebc("Y")...)
		if !bytes.Equal(out, want) {
			t.Fatalf("NullSpace=%v: %x want %x", enabled, out, want)
		}
		if s.buf[5].ch != 0 {
			t.Fatal("trailing null converted")
		}
	}
}

func TestNullSpaceHostMDTAndAttributes(t *testing.T) {
	s := newTest(t, cat(cmdEW, 2, orderSF, 0xc1, sba(4), "X", sba(10), orderSF, 0x60))
	s.nullSpace = true
	s.readModified(false)
	if s.buf[1].ch != 0 {
		t.Fatal("host-set MDT treated as local edit")
	}
	s.cursor = 4
	s.typeText("Y")
	s.buf[1].fg = 0xf2
	s.readModified(false)
	if s.buf[1].ch != 0x40 || s.buf[1].fg != 0xf2 {
		t.Fatal("lost null attributes")
	}
}

func TestNullSpaceInsertTrailingSpaces(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		s := newTest(t, cat(cmdEW, 2, orderSF, 0x40, "ab  ", orderSF, 0x60))
		s.nullSpace, s.cursor, s.insert = enabled, 1, true
		err := s.typeText("x")
		if enabled {
			if err != nil || row0(s)[1:5] != "xab " {
				t.Fatal("trailing space insertion", err, row0(s))
			}
		} else if !errors.Is(err, ErrOverflow) {
			t.Fatal("default changed", err)
		}
	}
}
