package kalium3270

import (
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/kaliumsoft/Kalium3270/internal/codepage"
)

// Errors returned by keyboard actions.
var (
	ErrLocked       = errors.New("kalium3270: keyboard locked")
	ErrProtected    = errors.New("kalium3270: protected position")
	ErrNumeric      = errors.New("kalium3270: numeric field")
	ErrOverflow     = errors.New("kalium3270: no room to insert")
	ErrUnmappable   = errors.New("kalium3270: character not in the code page")
	ErrNotSupported = errors.New("kalium3270: not supported in this session")
	ErrRange        = errors.New("kalium3270: out of range")
)

// editable reports whether the position under the cursor accepts input,
// locking the keyboard with an operator error if not.
func (s *screen) editable() error {
	if s.lock != Unlocked {
		return ErrLocked
	}
	if (s.sscp && s.cursor < s.sscpStart) || s.protected(s.cursor) {
		s.lock = LockProtected
		return ErrProtected
	}
	return nil
}

func (s *screen) setMDT(p int) {
	if f := s.field(p); f >= 0 {
		s.buf[f].fa |= faMDT
		s.buf[f].edited = true
		s.buf[f].primed = s.buf[f].validation != 0
	} else {
		s.dirty = true
	}
}

// Multi-character input can cross a validation boundary before the last rune.
// remain is the unapplied text when a trigger field fires mid-input.
func (s *screen) enterText(text string) (out []byte, remain string, err error) {
	if !s.validation {
		err = s.editMixed(func() error { return s.typeText(text) })
		return
	}
	for len(text) > 0 {
		_, n := utf8.DecodeRuneInString(text)
		if text[0] >= 'A' && text[0] <= 'Z' && strings.HasPrefix(text[n:], "\u0332") {
			n += len("\u0332")
		}
		out, err = s.checkedKey(func(sc *screen) ([]byte, error) {
			return nil, sc.editMixed(func() error { return sc.typeText(text[:n]) })
		})
		if out != nil || err != nil {
			return out, text[n:], err
		}
		text = text[n:]
	}
	return nil, "", nil
}

func (s *screen) typeText(text string) error {
	for len(text) > 0 {
		r, n := utf8.DecodeRuneInString(text)
		underlined := r >= 'A' && r <= 'Z' && strings.HasPrefix(text[n:], "\u0332")
		if underlined {
			n += len("\u0332")
		}
		text = text[n:]
		if err := s.editable(); err != nil {
			return err
		}
		if f := s.field(s.cursor); f >= 0 && s.buf[f].fa&faNumeric != 0 && !strings.ContainsRune("0123456789.-", r) {
			s.lock = LockNumeric
			return ErrNumeric
		}
		c, ok := s.encode(r)
		if underlined {
			c, ok = cell{ch: codepage.APLLetter(r), ge: true}, true
		}
		if !underlined && s.page != nil && s.page.Encode[r] > 255 {
			if err := s.putWide(s.page.Encode[r]); err != nil {
				return err
			}
			continue
		}
		if !ok {
			return ErrUnmappable
		}
		if err := s.putCharacter(c, true); err != nil {
			return err
		}
	}
	return nil
}

// fieldEnd returns the positions from the cursor to the end of its field
// (to the end of the buffer if unformatted).
func (s *screen) fieldEnd() (ps []int) {
	formatted := s.field(s.cursor) >= 0
	for p := s.cursor; !s.buf[p].isFA && len(ps) < len(s.buf); p = s.inc(p) {
		ps = append(ps, p)
		if !formatted && p == len(s.buf)-1 {
			break
		}
	}
	return ps
}

// makeRoom shifts the field right from the cursor up to its first null.
func (s *screen) makeRoom() bool {
	ps := s.fieldEnd()
	if s.nullSpace {
		if len(ps) == 0 {
			return false
		}
		last := ps[len(ps)-1]
		if s.buf[last].ch != 0 && s.buf[last].ch != 0x40 {
			return false
		}
		s.fillNullSpaces(s.inputField())
		for i := len(ps) - 1; i > 0; i-- {
			s.buf[ps[i]] = s.buf[ps[i-1]]
		}
		return true
	}
	for i, p := range ps {
		if s.buf[p].ch == 0 {
			for ; i > 0; i-- {
				s.buf[ps[i]] = s.buf[ps[i-1]]
			}
			return true
		}
	}
	return false
}

// newline moves to the first input position on or after the next line.
func (s *screen) newline() {
	p := (s.cursor/s.cols + 1) % s.rows * s.cols
	f := s.field(p)
	if f < 0 {
		s.cursor = p
		return
	}
	protected := s.buf[f].fa&faProtected != 0
	for range s.buf {
		if c := s.buf[p]; c.isFA {
			protected = c.fa&faProtected != 0
		} else if !protected {
			s.cursor = p
			return
		}
		p = s.inc(p)
	}
	s.cursor = 0
}

func (s *screen) delete() error {
	if err := s.editable(); err != nil {
		return err
	}
	ps := s.fieldEnd()
	count := 1
	if s.page != nil && s.buf[s.cursor].ch == si {
		s.cursor = s.dec(s.cursor)
		s.alignCursor()
		return s.delete()
	}
	if s.buf[s.cursor].pair == DBCSLead {
		count = 2
		if s.buf[s.dec(s.cursor)].ch == so && len(ps) >= 3 && s.buf[ps[2]].ch == si {
			s.cursor = s.dec(s.cursor)
			ps = s.fieldEnd()
			count = 4
		}
	} else if s.buf[s.cursor].ch == so && s.page != nil {
		for count < len(ps) && s.buf[ps[count-1]].ch != si {
			count++
		}
	}
	for i, p := range ps {
		c := cell{}
		if i+count < len(ps) {
			c = s.buf[ps[i+count]]
		}
		s.buf[p] = c
	}
	s.setMDT(s.cursor)
	return nil
}

// backspace removes the character before the cursor, stopping at the field start.
func (s *screen) backspace() error {
	if err := s.editable(); err != nil {
		return err
	}
	if s.sscp && s.cursor == s.sscpStart {
		return nil
	}
	p := s.dec(s.cursor)
	if s.buf[p].isFA || (s.cursor == 0 && s.field(0) < 0) {
		return nil
	}
	if s.page != nil && s.buf[p].ch == si {
		p = s.dec(p)
	}
	s.cursor = p
	s.alignCursor()
	return s.delete()
}

func (s *screen) eraseEOF() error {
	if err := s.editable(); err != nil {
		return err
	}
	if s.page != nil && (s.buf[s.cursor].pair == DBCSLead || s.buf[s.cursor].ch == si) {
		p := s.cursor
		for range s.buf {
			p = s.dec(p)
			if s.buf[p].isFA || s.buf[p].ch == si {
				break
			}
			if s.buf[p].ch == so {
				s.buf[s.cursor] = cell{ch: si}
				s.cursor = s.inc(s.cursor)
				break
			}
		}
	}
	for _, p := range s.fieldEnd() {
		s.buf[p] = cell{}
	}
	s.setMDT(s.cursor)
	return nil
}

func (s *screen) eraseInput() error {
	if s.lock != Unlocked {
		return ErrLocked
	}
	if s.sscp {
		clear(s.buf[s.sscpStart:])
		s.cursor = s.sscpStart
		return nil
	}
	s.eraseAllUnprotected()
	return nil
}

func (s *screen) tab() { s.cursor = s.firstInput(s.cursor) }

func (s *screen) backTab() {
	p := s.dec(s.cursor)
	for range s.buf {
		if s.isInputStart(p) && s.inc(p) != s.cursor {
			s.cursor = s.inc(p)
			return
		}
		p = s.dec(p)
	}
	s.cursor = 0
}

func (s *screen) home() { s.cursor = s.firstInput(len(s.buf) - 1) }

func (s *screen) move(delta int) {
	s.cursor = (s.cursor + delta + len(s.buf)) % len(s.buf)
	if delta == 1 && s.buf[s.cursor].pair == DBCSTrail {
		s.cursor = s.inc(s.cursor)
	} else {
		s.alignCursor()
	}
}

func (s *screen) setCursor(row, col int) error {
	if row < 0 || row >= s.rows || col < 0 || col >= s.cols {
		return ErrRange
	}
	s.cursor = row*s.cols + col
	s.alignCursor()
	return nil
}

// attention handles an AID key and returns the inbound data to send, nil if none.
func (s *screen) attention(aid byte) ([]byte, error) {
	if s.lock != Unlocked {
		return nil, ErrLocked
	}
	if s.validation && (aid == aidEnter || slices.Contains(pfAIDs[:], aid)) {
		if err := s.checkEntry(); err != nil {
			return nil, err
		}
	}
	if s.sscp {
		switch aid {
		case aidEnter:
			out := s.sscpInput()
			s.lock = LockSystem
			return append([]byte{}, out...), nil
		case aidClear:
			s.erase(false)
			s.sscp = true
			return nil, nil
		}
		return nil, ErrNotSupported
	}
	if aid == aidClear {
		s.erase(false)
	}
	s.aid, s.lock = aid, LockSystem
	return s.readModified(false), nil
}

func (s *screen) putCharacter(c cell, advance bool) error {
	if s.page != nil {
		if s.buf[s.cursor].ch == si {
			s.cursor = s.inc(s.cursor)
			if s.protected(s.cursor) {
				s.cursor = s.dec(s.cursor)
				return ErrOverflow
			}
		}
		if s.buf[s.cursor].pair != SingleByte || s.buf[s.cursor].ch == so {
			return ErrUnmappable
		}
	}
	if s.insert && !s.makeRoom() {
		s.lock = LockOverflow
		return ErrOverflow
	}
	if f := s.field(s.cursor); f >= 0 && s.buf[f].cs == 0xf1 && !c.ge {
		c.cs = 0xf0
	}
	s.buf[s.cursor] = c
	s.setMDT(s.cursor)
	if !advance {
		return nil
	}
	s.advance()
	return nil
}
func (s *screen) advance() {
	s.cursor = s.inc(s.cursor)
	if c := s.buf[s.cursor]; c.isFA {
		if c.fa&(faProtected|faNumeric) == faProtected|faNumeric { // auto-skip
			s.cursor = s.firstInput(s.cursor)
		} else {
			s.cursor = s.inc(s.cursor)
		}
	}
}

func (s *screen) special(ch byte, dup bool) error {
	if s.nvt {
		return ErrNotSupported
	}
	if err := s.editable(); err != nil {
		return err
	}
	if f := s.field(s.cursor); f >= 0 && s.buf[f].fa&faNumeric != 0 {
		s.lock = LockNumeric
		return ErrNumeric
	}
	if err := s.putCharacter(cell{ch: ch}, !dup); err != nil {
		return err
	}
	if dup {
		s.tab()
	}
	return nil
}

func (s *screen) cursorSelect() ([]byte, error) {
	if s.lock != Unlocked {
		return nil, ErrLocked
	}
	if s.nvt || s.sscp {
		return nil, ErrNotSupported
	}
	f := s.field(s.cursor)
	if f < 0 || s.buf[f].fa&faDisplay != 0x04 && s.buf[f].fa&faDisplay != 0x08 {
		return nil, ErrNotSupported
	}
	p := s.inc(f)
	if s.buf[p].isFA {
		return nil, ErrNotSupported
	}
	// Designators are fixed EBCDIC control conventions, independent of code page.
	switch s.buf[p].ch {
	case 0x6e: // > deselects
		s.buf[p].ch = 0x6f
		s.buf[f].fa &^= faMDT
	case 0x6f: // ? selects
		s.buf[p].ch = 0x6e
		s.buf[f].fa |= faMDT
	case 0, 0x40:
		s.buf[f].fa |= faMDT
		return s.attention(aidSelect)
	case 0x50: // & sends Enter
		s.buf[f].fa |= faMDT
		return s.attention(aidEnter)
	default:
		return nil, ErrNotSupported
	}
	return nil, nil
}

func (s *screen) word(direction int) {
	if s.nvt {
		return
	}
	sn := s.snapshot()
	word := func(p int) bool {
		c := sn.Cells[p]
		return !c.FieldStart && !c.Protected && s.buf[p].ch != 0 && s.buf[p].ch != 0x40
	}
	p := s.cursor
	step := func() { p = (p + direction + len(s.buf)) % len(s.buf) }
	if direction > 0 {
		for range s.buf {
			if !word(p) {
				break
			}
			step()
		}
	} else {
		step()
	}
	for range s.buf {
		if word(p) {
			if direction < 0 {
				for range len(s.buf) - 1 {
					prev := s.dec(p)
					if !word(prev) {
						break
					}
					p = prev
				}
			}
			s.cursor = p
			return
		}
		step()
	}
}

func (s *screen) deleteWord() error {
	if err := s.editable(); err != nil {
		return err
	}
	p := s.cursor
	blank := func(p int) bool { return s.buf[p].ch == 0 || s.buf[p].ch == 0x40 }
	start := p
	for range s.buf {
		prev := s.dec(p)
		if s.buf[prev].isFA || p == 0 && s.field(p) < 0 || !blank(prev) {
			break
		}
		p = prev
	}
	for range s.buf {
		prev := s.dec(p)
		if s.buf[prev].isFA || p == 0 && s.field(p) < 0 || blank(prev) {
			break
		}
		p = prev
	}
	if p == start {
		return nil
	}
	s.cursor = p
	ps := s.fieldEnd()
	n := (start - p + len(s.buf)) % len(s.buf)
	for i, addr := range ps {
		if i+n < len(ps) {
			s.buf[addr] = s.buf[ps[i+n]]
		} else {
			s.buf[addr] = cell{}
		}
	}
	s.setMDT(p)
	return nil
}
