package kalium3270

func (s *screen) inputField() []int {
	start := 0
	if f := s.field(s.cursor); f >= 0 {
		start = s.inc(f)
	}
	var ps []int
	for p := start; !s.buf[p].isFA && len(ps) < len(s.buf); p = s.inc(p) {
		ps = append(ps, p)
	}
	return ps
}

// fillNullSpaces keeps attributes while preserving blanks before the last graphic.
func (s *screen) fillNullSpaces(ps []int) {
	last := -1
	for i, p := range ps {
		if c := s.buf[p].ch; c != 0 && c != 0x40 {
			last = i
		}
	}
	for _, p := range ps[:last+1] {
		if s.buf[p].ch == 0 && s.buf[p].pair == SingleByte {
			s.buf[p].ch = 0x40
		}
	}
}

func (s *screen) normalizeNulls() {
	f := s.field(0)
	if f < 0 {
		if s.dirty {
			s.fillNullSpaces(s.inputField())
		}
		return
	}
	var ps []int
	edited := false
	for n, p := 0, f; n < len(s.buf); n, p = n+1, s.inc(p) {
		if s.buf[p].isFA {
			if edited {
				s.fillNullSpaces(ps)
			}
			ps = ps[:0]
			edited = s.buf[p].edited
		} else {
			ps = append(ps, p)
		}
	}
	if edited {
		s.fillNullSpaces(ps)
	}
}
