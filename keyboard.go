package kalium3270

import (
	"errors"
	"strings"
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
	if s.protected(s.cursor) {
		s.lock = LockProtected
		return ErrProtected
	}
	return nil
}

func (s *screen) setMDT(p int) {
	if f := s.field(p); f >= 0 {
		s.buf[f].fa |= faMDT
	}
}

func (s *screen) typeText(text string) error {
	for _, r := range text {
		if err := s.editable(); err != nil {
			return err
		}
		if f := s.field(s.cursor); f >= 0 && s.buf[f].fa&faNumeric != 0 && !strings.ContainsRune("0123456789.-", r) {
			s.lock = LockNumeric
			return ErrNumeric
		}
		b, ok := s.cp.EncodeRune(r)
		if !ok || b < 0x40 {
			return ErrUnmappable
		}
		if s.insert && !s.makeRoom() {
			s.lock = LockOverflow
			return ErrOverflow
		}
		s.buf[s.cursor] = cell{ch: b}
		s.setMDT(s.cursor)
		s.cursor = s.inc(s.cursor)
		if c := s.buf[s.cursor]; c.isFA {
			if c.fa&(faProtected|faNumeric) == faProtected|faNumeric { // auto-skip
				s.cursor = s.firstInput(s.cursor)
			} else {
				s.cursor = s.inc(s.cursor)
			}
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
	for i, p := range ps {
		c := cell{}
		if i+1 < len(ps) {
			c = s.buf[ps[i+1]]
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
	p := s.dec(s.cursor)
	if s.buf[p].isFA || (s.cursor == 0 && s.field(0) < 0) {
		return nil
	}
	s.cursor = p
	return s.delete()
}

func (s *screen) eraseEOF() error {
	if err := s.editable(); err != nil {
		return err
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
}

func (s *screen) setCursor(row, col int) error {
	if row < 0 || row >= s.rows || col < 0 || col >= s.cols {
		return ErrRange
	}
	s.cursor = row*s.cols + col
	return nil
}

// attention handles an AID key and returns the inbound data to send, nil if none.
func (s *screen) attention(aid byte) ([]byte, error) {
	if s.lock != Unlocked {
		return nil, ErrLocked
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
