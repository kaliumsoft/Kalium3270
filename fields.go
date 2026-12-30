package kalium3270

import "errors"

// Field validation bits from the extended field attribute.
const (
	Trigger        byte = 1
	MandatoryEntry byte = 2
	MandatoryFill  byte = 4
	OutlineBottom  byte = 1
	OutlineRight   byte = 2
	OutlineTop     byte = 4
	OutlineLeft    byte = 8
)

var ErrValidation = errors.New("kalium3270: field validation failed")

func (s *screen) invalid(p int) error {
	s.cursor = p
	s.lock = LockValidation
	return ErrValidation
}

func (s *screen) checkEntry() error {
	for i, c := range s.buf {
		if c.isFA && c.validation&MandatoryEntry != 0 && c.fa&(faProtected|faMDT) == 0 {
			return s.invalid(s.inc(i))
		}
	}
	return nil
}

// Validation applies to queued keys at execution time as well as direct keys.
func (s *screen) checkedKey(fn func(*screen) ([]byte, error)) ([]byte, error) {
	if !s.validation || s.lock != Unlocked {
		return fn(s)
	}
	old := s.cursor
	f := s.field(old)
	out, err := fn(s)
	if err != nil || f < 0 || !s.buf[f].isFA || !s.buf[f].primed || s.buf[f].fa&faProtected != 0 {
		return out, err
	}
	flags := s.buf[f].validation
	if out != nil && (s.aid == aidClear || s.aid == aidPA1 || s.aid == aidPA2 || s.aid == aidPA3) {
		return out, nil
	}
	if out == nil && s.field(s.cursor) == f {
		return out, nil
	}
	if flags&MandatoryFill != 0 {
		missing := -1
		for p := s.inc(f); !s.buf[p].isFA; p = s.inc(p) {
			switch s.buf[p].ch {
			case 0:
				if missing < 0 {
					missing = p
				}
			case 0x1c, 0x3f:
				missing = -1
				goto filled
			default:
				if missing >= 0 {
					return nil, s.invalid(missing)
				}
			}
		}
		if missing >= 0 {
			return nil, s.invalid(missing)
		}
	}
filled:
	if out != nil || flags&Trigger == 0 {
		return out, nil
	}
	s.buf[f].primed = false
	s.resume = s.cursor + 1
	s.cursor = old
	s.lock, s.aid = LockSystem, 0x7f
	data := appendAddress([]byte{s.aid}, old)
	data = appendAddress(append(data, orderSBA), s.inc(f))
	var cur cell
	for p := s.inc(f); !s.buf[p].isFA; p = s.inc(p) {
		if s.buf[p].ch != 0 {
			data = s.appendChar(data, s.buf[p], &cur)
		}
	}
	return data, nil
}

// FieldEnd moves to the position following the last nonblank in the field.
func (s *Session) FieldEnd() error {
	return s.do(func(sc *screen) error {
		if err := sc.editable(); err != nil {
			return err
		}
		ps := sc.inputField()
		if len(ps) == 0 {
			return ErrProtected
		}
		for i := len(ps) - 1; i >= 0; i-- {
			if c := sc.buf[ps[i]]; c.ch != 0 && (c.ch != 0x40 || c.pair != SingleByte) {
				sc.cursor = ps[min(i+1, len(ps)-1)]
				if i == len(ps)-1 {
					sc.alignCursor()
				}
				return nil
			}
		}
		sc.cursor = ps[0]
		return nil
	})
}

// DeleteField clears the current input field and returns to its first address.
func (s *Session) DeleteField() error {
	return s.do(func(sc *screen) error {
		if err := sc.editable(); err != nil {
			return err
		}
		ps := sc.inputField()
		if len(ps) == 0 {
			return ErrProtected
		}
		sc.cursor = ps[0]
		return sc.eraseEOF()
	})
}

// TestRequest sends the classic 3270 test request header and modified data.
func (s *Session) TestRequest() error {
	return s.key(func(sc *screen) ([]byte, error) {
		if sc.sscp || sc.nvt {
			return nil, ErrNotSupported
		}
		if sc.lock != Unlocked {
			return nil, ErrLocked
		}
		sc.aid, sc.lock = 0xf0, LockSystem
		return sc.readModified(false), nil
	}, 1)
}

// PasteOptions controls how multiline form input traverses the buffer.
type PasteOptions struct {
	KeepMargin    bool
	SkipProtected bool
}

// Paste treats newlines and tabs as local movement and never generates Enter.
func (s *Session) Paste(text string, opt PasteOptions) error {
	return s.key(func(sc *screen) ([]byte, error) {
		if sc.nvt {
			return nil, ErrNotSupported
		}
		margin := sc.cursor % sc.cols
		cr := false
		for _, r := range text {
			if r == '\n' && cr {
				cr = false
				continue
			}
			cr = r == '\r'
			out, err := sc.checkedKey(func(sc *screen) ([]byte, error) {
				switch r {
				case '\n', '\r':
					if opt.KeepMargin {
						sc.cursor = (sc.cursor/sc.cols+1)%sc.rows*sc.cols + margin
					} else {
						sc.newline()
					}
				case '\t':
					sc.tab()
				default:
					if r < 32 || r == 127 {
						return nil, ErrUnmappable
					}
					if opt.SkipProtected && sc.protected(sc.cursor) {
						sc.move(1)
						return nil, nil
					}
					sc.alignCursor()
					return nil, sc.editMixed(func() error { return sc.typeText(string(r)) })
				}
				return nil, nil
			})
			if err != nil || out != nil {
				return out, err
			}
		}
		return nil, nil
	}, len(text)+1)
}
