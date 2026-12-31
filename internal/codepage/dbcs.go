package codepage

import (
	"unicode"
	"unicode/utf8"
)

type MixedPage struct {
	SingleID, DoubleID uint32
	chars              [65536]rune
	Encode             map[rune]uint16
}

func mixed(single, double uint32, table string) *MixedPage {
	p := &MixedPage{SingleID: single, DoubleID: double, Encode: make(map[rune]uint16)}
	for len(table) > 0 {
		b := uint16(table[0])<<8 | uint16(table[1])
		r := rune(table[2])<<8 | rune(table[3])
		p.chars[b] = r
		if table[4] == 0 {
			p.Encode[r] = b
		}
		table = table[5:]
	}
	return p
}

var Mixed = map[int]*MixedPage{
	930: mixed(0x04940122, 0x0172012c, table930),
	939: mixed(0x04940403, 0x0172012c, table939),
	933: mixed(0x04950341, 0x03a60342, table933),
	935: mixed(0x04960344, 0x04380345, table935),
	937: mixed(0x04970025, 0x03a70343, table937),
}

func (p *MixedPage) Decode(b uint16) rune {
	if b == 0 {
		return ' '
	}
	if r := p.chars[b]; r != 0 && !unicode.IsControl(r) {
		return r
	}
	return utf8.RuneError
}
