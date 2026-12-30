package kalium3270

import (
	"strings"

	"golang.org/x/text/encoding/charmap"
)

// BindInfo describes the last accepted BIND. A zero RU size means unspecified.
type BindInfo struct {
	Bound                                                  bool
	PrimaryLU                                              string
	PrimaryRU, SecondaryRU                                 int
	DefaultRows, DefaultCols, AlternateRows, AlternateCols int
}

// BindInfo returns a copy of the active BIND parameters.
func (s *Session) BindInfo() BindInfo { s.mu.Lock(); defer s.mu.Unlock(); return s.bindInfo }

func ruLimit(v byte) int {
	if v&0x80 == 0 {
		return 0
	}
	return int(v>>4) << (v & 15)
}

func (s *Session) acceptBind(data []byte) error {
	var name strings.Builder
	if len(data) > 27 {
		n := int(data[27])
		if n > 8 || len(data) < 28+n {
			return errData
		}
		for _, b := range data[28 : 28+n] {
			if b < 0x40 {
				return errData
			}
			name.WriteRune(charmap.CodePage037.DecodeByte(b))
		}
	}
	tmp := *s.screen
	if err := tmp.bind(data); err != nil {
		return err
	}
	s.parts = nil
	tmp.explicit, tmp.pid, tmp.view = false, 0, viewport{}
	*s.screen = tmp
	if s.unlockOnBind {
		s.screen.lock = Unlocked
	}
	s.bindInfo = BindInfo{true, strings.TrimSpace(name.String()), ruLimit(data[11]), ruLimit(data[10]), tmp.defaultRows, tmp.defaultCols, tmp.altRows, tmp.altCols}
	return nil
}

// validSize fits the 3270 14-bit address space without overflowing an int.
func validSize(rows, cols int) bool {
	return rows >= 24 && cols >= 80 && rows <= 16383/cols
}

func (s *screen) bind(data []byte) error {
	if len(data) < 25 || data[0] != 0x31 {
		return errData
	}
	dr, dc, ar, ac := 24, 80, s.maxRows, s.maxCols
	switch data[24] {
	case 0x00, 0x02:
		ar, ac = 24, 80
	case 0x03:
	case 0x7e:
		dr, dc = int(data[20]), int(data[21])
		ar, ac = dr, dc
	case 0x7f:
		dr, dc, ar, ac = int(data[20]), int(data[21]), int(data[22]), int(data[23])
	default:
		return errData
	}
	if !validSize(dr, dc) || !validSize(ar, ac) || dr > s.maxRows || ar > s.maxRows || dc > s.maxCols || ac > s.maxCols {
		return errData
	}
	s.defaultRows, s.defaultCols, s.altRows, s.altCols = dr, dc, ar, ac
	s.erase(false)
	s.lock = LockSystem
	return nil
}
