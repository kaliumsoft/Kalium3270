package kalium3270

import (
	"bytes"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// NVT parser state persists across Telnet records.
type nvtState struct {
	escape      string
	utf8        []byte
	saved       int
	top, bottom int
	attr        cell
}

func (s *screen) writeNVT(data []byte) {
	if !s.nvt {
		s.erase(false)
		s.nvt = true
	}
	s.lock = Unlocked
	for _, b := range data {
		s.nvtByte(b)
	}
}

func (s *screen) nvtByte(b byte) {
	st := &s.nvtState
	if st.escape != "" {
		// Control strings (OSC/DCS/APC/PM) never become screen contents.
		if len(st.escape) >= 2 && strings.ContainsRune("]P_^", rune(st.escape[1])) {
			if b == 7 || b == '\\' && strings.HasSuffix(st.escape, "\x1b") {
				st.escape = ""
				return
			}
			st.escape = st.escape[:2]
			if b == 0x1b {
				st.escape += "\x1b"
			}
			return
		}
		st.escape += string(b)
		if len(st.escape) == 2 {
			switch b {
			case '[', ']', 'P', '_', '^':
				return
			case '7':
				st.saved = s.cursor
			case '8':
				s.cursor = st.saved
			case 'M':
				if s.cursor/s.cols == st.top {
					s.scrollRegion(st.top, s.bottom(), 1, true)
				} else if s.cursor >= s.cols {
					s.cursor -= s.cols
				}
			case 'D':
				s.nvtLinefeed()
			case 'E':
				s.cursor -= s.cursor % s.cols
				s.nvtLinefeed()
			case 'c':
				s.erase(false)
				s.nvt = true
				s.lock = Unlocked
			}
			st.escape = ""
			return
		}
		if b >= 0x40 && b <= 0x7e {
			s.nvtCSI(st.escape[2:len(st.escape)-1], b)
			st.escape = ""
		} else if len(st.escape) > 64 || b < 0x20 {
			st.escape = ""
		}
		return
	}
	if b < 0x20 || b == 0x7f {
		st.utf8 = nil
		switch b {
		case 0x1b:
			st.escape = "\x1b"
		case 7:
			s.alarms++
		case '\b':
			if s.cursor%s.cols > 0 {
				s.cursor--
			}
		case '\t':
			s.cursor = s.cursor/s.cols*s.cols + min((s.cursor%s.cols/8+1)*8, s.cols-1)
		case '\r':
			s.cursor -= s.cursor % s.cols
		case '\n', '\v', '\f':
			s.nvtLinefeed()
		}
		return
	}
	st.utf8 = append(st.utf8, b)
	for utf8.FullRune(st.utf8) {
		r, n := utf8.DecodeRune(st.utf8)
		st.utf8 = st.utf8[n:]
		if unicode.IsPrint(r) {
			s.buf[s.cursor] = st.attr
			s.buf[s.cursor].rune = r
			if s.cursor%s.cols == s.cols-1 {
				s.cursor -= s.cols - 1
				s.nvtLinefeed()
			} else {
				s.cursor++
			}
		}
	}
}

func (s *screen) bottom() int {
	if s.nvtState.bottom == 0 {
		return s.rows - 1
	}
	return s.nvtState.bottom
}

func (s *screen) scrollRegion(top, bottom, n int, down bool) {
	area := s.buf[top*s.cols : (bottom+1)*s.cols]
	size := min(len(area), n*s.cols)
	if down {
		copy(area[size:], area)
		clear(area[:size])
	} else {
		copy(area, area[size:])
		clear(area[len(area)-size:])
	}
}

func (s *screen) nvtLinefeed() {
	if s.cursor/s.cols == s.bottom() {
		s.scrollRegion(s.nvtState.top, s.bottom(), 1, false)
	} else if s.cursor/s.cols < s.rows-1 {
		s.cursor += s.cols
	}
}

func (s *screen) nvtCSI(params string, final byte) {
	parts := strings.Split(params, ";")
	nums := make([]int, len(parts))
	for i, p := range parts {
		if p == "" {
			continue
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || n > 16383 {
			return
		}
		nums[i] = n
	}
	n := max(1, nums[0])
	row, col := s.cursor/s.cols, s.cursor%s.cols
	st := &s.nvtState
	switch final {
	case 'm':
		for _, v := range nums {
			colors := [8]Color{ColorBlack, ColorRed, ColorGreen, ColorYellow, ColorBlue, ColorPurple, ColorTurquoise, ColorWhite}
			switch {
			case v == 0:
				st.attr = cell{}
			case v == 1:
				st.attr.bold = true
			case v == 4:
				st.attr.hl = 0xf4
			case v == 5:
				st.attr.hl = 0xf1
			case v == 7:
				st.attr.hl = 0xf2
			case v == 22:
				st.attr.bold = false
			case v == 24 || v == 25 || v == 27:
				st.attr.hl = 0
			case v >= 30 && v <= 37:
				st.attr.fg = 0xf0 + byte(colors[v-30])
			case v >= 40 && v <= 47:
				st.attr.bg = 0xf0 + byte(colors[v-40])
			case v == 39:
				st.attr.fg = 0
			case v == 49:
				st.attr.bg = 0
			}
		}
	case 'r':
		end := s.rows
		if len(nums) > 1 && nums[1] != 0 {
			end = nums[1]
		}
		if n < end && end <= s.rows {
			st.top, st.bottom = n-1, end-1
			row, col = 0, 0
		}
	case 'S', 'T':
		s.scrollRegion(st.top, s.bottom(), n, final == 'T')
	case 'L', 'M':
		if row >= st.top && row <= s.bottom() {
			s.scrollRegion(row, s.bottom(), n, final == 'L')
		}
	case 'P', '@', 'X':
		line := s.buf[s.cursor : (row+1)*s.cols]
		n = min(n, len(line))
		switch final {
		case 'P':
			copy(line, line[n:])
			clear(line[len(line)-n:])
		case '@':
			copy(line[n:], line)
			clear(line[:n])
		case 'X':
			clear(line[:n])
		}
	case 'd':
		row = min(s.rows-1, n-1)
	case 'E':
		row, col = min(s.rows-1, row+n), 0
	case 'F':
		row, col = max(0, row-n), 0
	case 'A':
		row = max(0, row-n)
	case 'B':
		row = min(s.rows-1, row+n)
	case 'C':
		col = min(s.cols-1, col+n)
	case 'D':
		col = max(0, col-n)
	case 'G':
		col = min(s.cols-1, n-1)
	case 'H', 'f':
		row, col = min(s.rows-1, n-1), 0
		if len(nums) > 1 {
			col = min(s.cols-1, max(1, nums[1])-1)
		}
	case 'J':
		switch nums[0] {
		case 0:
			clear(s.buf[s.cursor:])
		case 1:
			clear(s.buf[:s.cursor+1])
		case 2:
			clear(s.buf)
		}
	case 'K':
		switch nums[0] {
		case 0:
			clear(s.buf[s.cursor : (row+1)*s.cols])
		case 1:
			clear(s.buf[row*s.cols : s.cursor+1])
		case 2:
			clear(s.buf[row*s.cols : (row+1)*s.cols])
		}
	case 's':
		s.nvtState.saved = s.cursor
	case 'u':
		row, col = s.nvtState.saved/s.cols, s.nvtState.saved%s.cols
	}
	s.cursor = row*s.cols + col
}

// sendNVT returns false when the session is in 3270 mode.
func (s *Session) sendNVT(text string) (bool, error) {
	s.mu.Lock()
	nvt, closed, extended, echo := s.screen.nvt, s.closed, s.tn3270e, s.remoteEcho
	s.mu.Unlock()
	if !nvt {
		return false, nil
	}
	if closed {
		return true, ErrClosed
	}
	data := []byte(text)
	var err error
	if extended {
		err = s.sendData(dtNVT, data)
	} else {
		data = bytes.ReplaceAll(data, []byte{tnIAC}, []byte{tnIAC, tnIAC})
		err = s.raw(data...)
	}
	if err == nil && !echo {
		s.mu.Lock()
		if s.screen.nvt {
			s.screen.writeNVT([]byte(text))
		}
		s.mu.Unlock()
		s.changed()
	}
	return true, err
}
