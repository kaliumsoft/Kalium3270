package kalium3270

import (
	"encoding/binary"
	"strings"
	"unicode"
	"unicode/utf8"
)

// DBCSState describes a host address within a double-byte glyph.
type DBCSState uint8

const (
	SingleByte DBCSState = iota
	DBCSLead
	DBCSTrail
)

type mixedPage struct {
	singleID, doubleID uint32
	chars              [65536]rune
	encode             map[rune]uint16
}

func mixed(single, double uint32, table string) *mixedPage {
	p := &mixedPage{singleID: single, doubleID: double, encode: make(map[rune]uint16)}
	for len(table) > 0 {
		b := uint16(table[0])<<8 | uint16(table[1])
		r := rune(table[2])<<8 | rune(table[3])
		p.chars[b] = r
		if table[4] == 0 {
			p.encode[r] = b
		}
		table = table[5:]
	}
	return p
}

var pages = map[int]*mixedPage{
	930: mixed(0x04940122, 0x0172012c, table930),
	939: mixed(0x04940403, 0x0172012c, table939),
	933: mixed(0x04950341, 0x03a60342, table933),
	935: mixed(0x04960344, 0x04380345, table935),
	937: mixed(0x04970025, 0x03a70343, table937),
}

func (p *mixedPage) decode(b uint16) rune {
	if b == 0 {
		return ' '
	}
	if r := p.chars[b]; r != 0 && !unicode.IsControl(r) {
		return r
	}
	return utf8.RuneError
}

// DisplayText omits the second host position of each double-byte character.
func (s Screen) DisplayText() string {
	var b strings.Builder
	for i, c := range s.Cells {
		if i > 0 && i%s.Cols == 0 {
			b.WriteByte('\n')
		}
		if c.DBCS != DBCSTrail {
			b.WriteRune(c.Rune)
		}
	}
	return b.String()
}

func (s *screen) charsetReply() []byte {
	out := []byte{0x8e, 0, 9, 12, 0, 0, 0, 0, 11}
	out = binary.BigEndian.AppendUint32(append(out, 0, 0, 0, 0, 0, 0, 0), s.page.singleID)
	out = append(out, 1, 0, 0xf1, 0, 0, 0, 0, 3, 0xc3, 1, 0x36)
	return binary.BigEndian.AppendUint32(append(out, 0x80, 0x20, 0xf8, 18, 12, 0x41, 0x7f), s.page.doubleID)
}

const (
	so = 0x0e
	si = 0x0f
)

// Recompute pairs from the complete buffer so SBA updates can replace either half.
func (s *screen) pairs() error {
	if s.page == nil || s.nvt || s.sscp {
		return nil
	}
	start := 0
	if f := s.field(0); f >= 0 {
		start = f
	}
	var field byte
	shifted := false
	lead := -1
	for i, p := 0, start; i < len(s.buf); i, p = i+1, s.inc(p) {
		c := &s.buf[p]
		c.pair = SingleByte
		if c.isFA {
			if shifted || lead >= 0 {
				return errData
			}
			field = c.cs
			continue
		}
		wide := pick(c.cs, field) == 0xf8
		if !c.ge && (c.ch == so || c.ch == si) {
			if wide || lead >= 0 || shifted == (c.ch == so) {
				return errData
			}
			shifted = c.ch == so
			continue
		}
		if !wide && !shifted {
			if lead >= 0 {
				return errData
			}
			continue
		}
		if c.ge {
			return errData
		}
		if lead < 0 {
			lead = p
			continue
		}
		a, b := s.buf[lead].ch, c.ch
		if !(a == 0 && b == 0 || a == 0x40 && b == 0x40 || a >= 0x41 && a <= 0xfe && b >= 0x41 && b <= 0xfe) {
			return errData
		}
		s.buf[lead].pair, c.pair = DBCSLead, DBCSTrail
		lead = -1
	}
	if shifted || lead >= 0 {
		return errData
	}
	return nil
}

func (s *screen) wideAt(p int) bool {
	for range s.buf {
		p = s.dec(p)
		c := s.buf[p]
		if c.isFA {
			return c.cs == 0xf8
		}
		if c.ch == si {
			return false
		}
		if c.ch == so {
			return true
		}
	}
	return false
}

func (s *screen) alignCursor() {
	if s.buf[s.cursor].pair == DBCSTrail {
		s.cursor = s.dec(s.cursor)
	}
}

// Mixed fields store shift orders in addressable cells. Extend an adjacent
// run by replacing its SI and writing a new SI after the new character.
func (s *screen) putWide(pair uint16) error {
	p := s.cursor
	f := s.field(p)
	fixed := f >= 0 && s.buf[f].cs == 0xf8
	seq := []cell{{ch: byte(pair >> 8)}, {ch: byte(pair)}}
	old := s.buf[p]
	if !fixed && old.pair != DBCSLead && old.cs != 0xf8 {
		if old.ch != si {
			seq = append([]cell{{ch: so}}, seq...)
		}
		seq = append(seq, cell{ch: si})
	} else if !fixed {
		seq[0].cs, seq[1].cs = old.cs, old.cs
	}
	ps := make([]int, 0, len(seq))
	for q := p; len(ps) < len(seq) && len(ps) < len(s.buf) && !s.buf[q].isFA; q = s.inc(q) {
		ps = append(ps, q)
		if f < 0 && q == len(s.buf)-1 {
			break
		}
	}
	if len(ps) < len(seq) {
		s.lock = LockOverflow
		return ErrOverflow
	}
	// Overwrite can be rolled back with only the cells touched. Insertion
	// shifts the suffix and needs a complete copy.
	save := *s
	var prior [4]cell
	if s.insert {
		s.buf = append([]cell(nil), s.buf...)
	} else {
		for i, p := range ps {
			prior[i] = s.buf[p]
		}
	}
	for i, c := range seq {
		s.cursor = ps[i]
		if s.insert && !(i == 0 && old.ch == si) && !s.makeRoom() {
			*s = save
			s.lock = LockOverflow
			return ErrOverflow
		}
		s.buf[s.cursor] = c
	}
	if len(seq) == 2 {
		s.advance()
	}
	if err := s.pairs(); err != nil {
		*s = save
		if !s.insert {
			for i, p := range ps {
				s.buf[p] = prior[i]
			}
			_ = s.pairs()
		}
		s.lock = LockOverflow
		return ErrOverflow
	}
	s.setMDT(p)
	return nil
}

// Validate edits that can shift or truncate a DBCS run before publishing them.
// editMixed copies the whole buffer for rollback: a keystroke edit can break
// DBCS shift pairing anywhere, and pairs() validates the entire buffer, so
// there is no sub-O(n) black-box rollback without tracking modified cells.
// Bounded by screen size (max 16,383 cells); mixed EBCDIC sessions only.
func (s *screen) editMixed(fn func() error) error { // shortcut: full-buffer copy is the DBCS rollback cost, bounded by max screen size; mixed sessions only.
	if s.page == nil || s.nvt {
		return fn()
	}
	save := *s
	s.buf = append([]cell(nil), s.buf...)
	if err := fn(); err != nil {
		if s.pairs() != nil {
			lock := s.lock
			*s = save
			s.lock = lock
		}
		return err
	}
	if err := s.pairs(); err != nil {
		*s = save
		s.lock = LockOverflow
		return ErrOverflow
	}
	s.alignCursor()
	return nil
}
