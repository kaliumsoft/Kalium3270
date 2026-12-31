package kalium3270

import "github.com/kaliumsoft/Kalium3270/internal/codepage"

func (p *printerState) scs(data []byte) error {
	data = append(p.pending, data...)
	p.pending = nil
	if len(data) > maxRecord+258 {
		return errTooLong
	}
	if len(data) > 0 {
		p.active = true
	}
	for i := 0; i < len(data); {
		b := data[i]
		n := 1
		switch b {
		case 0x08:
			n = 2
		case 0x28:
			n = 3
		case 0x35:
			if len(data)-i < 2 {
				p.pending = append([]byte(nil), data[i:]...)
				return nil
			}
			n = 2 + int(data[i+1])
		case 0x2b:
			if len(data)-i < 3 {
				p.pending = append([]byte(nil), data[i:]...)
				return nil
			}
			if data[i+2] == 0 {
				return errData
			}
			n = 2 + int(data[i+2])
		}
		if len(data)-i < n {
			p.pending = append([]byte(nil), data[i:]...)
			return nil
		}
		d := data[i : i+n]
		i += n
		switch b {
		case 0: // Null consumes no print position.
		case 0x16:
			if p.pos > p.left {
				p.pos--
			}
		case 0x0d:
			p.pos = p.left
		case 0x14, 0x24, 0x2f: // Presentation and bell controls do not emit text.
		case 0x0c:
			if err := p.formfeed(); err != nil {
				return err
			}
		case 0x05:
			pos := p.pos + 1
			for pos < p.right && !p.htabs[pos] {
				pos++
			}
			if pos < p.right {
				p.pos = pos
			} else if err := p.put(' '); err != nil {
				return err
			}
		case 0x15, 0x1e:
			if err := p.flushLine(true, true); err != nil {
				return err
			}
		case 0x25, 0x04:
			if err := p.flushLine(true, false); err != nil {
				return err
			}
		case 0x0b:
			row := p.row + 1
			for row < len(p.vtabs) && !p.vtabs[row] {
				row++
			}
			if row == len(p.vtabs) {
				row = p.row + 1
			}
			for p.row < row {
				if err := p.flushLine(true, false); err != nil {
					return err
				}
			}
		case 0x08:
			r := codepage.Graphic[d[1]]
			if r == 0 {
				r = '?'
			}
			if err := p.put(r); err != nil {
				return err
			}
		case 0x28:
			if d[1] == 0 {
				p.charset = 0
			} else if d[1] == 0x42 {
				if d[2] != 0 && d[2] != 0xf0 && d[2] != 0xf1 {
					return ErrNotSupported
				}
				p.charset = d[2]
			}
		case 0x35:
			if p.rawBytes+len(d)-2 > maxRecord || p.pos >= len(p.raw) {
				return errTooLong
			}
			p.raw[p.pos] = append(p.raw[p.pos], d[2:]...)
			p.rawBytes += len(d) - 2
		case 0x2b:
			if err := p.scsFormat(d[1], d[3:]); err != nil {
				return err
			}
		case 0x0e, 0x0f:
			return ErrNotSupported
		default:
			r := ' '
			if b >= 0x40 {
				if p.charset == 0xf1 {
					r = codepage.Graphic[b]
					if r == 0 {
						r = '?'
					}
				} else {
					r = p.cp.DecodeByte(b)
				}
			}
			if err := p.put(r); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *printerState) scsFormat(kind byte, args []byte) error {
	switch kind {
	case 0xc1: // SHF: maximum width, left/right margins, horizontal tab stops.
		p.width, p.left, p.right = 132, 0, 132
		clear(p.htabs[:])
		if len(args) > 0 && args[0] != 0 {
			p.width = int(args[0])
			p.right = p.width
		}
		if len(args) > 1 && args[1] > 0 && int(args[1]) <= p.width {
			p.left = int(args[1]) - 1
		}
		if len(args) > 2 && int(args[2]) > p.left && int(args[2]) <= p.width {
			p.right = int(args[2])
		}
		for i := 3; i < len(args); i++ {
			if args[i] > 0 && int(args[i]) <= p.width {
				p.htabs[int(args[i])-1] = true
			}
		}
		if p.pos < p.left || p.pos >= p.right {
			p.pos = p.left
		}
	case 0xc2: // SVF: page length, top/bottom margins, vertical tabs.
		p.top, p.bottom = 0, 0
		clear(p.vtabs[:])
		if len(args) > 0 {
			p.bottom = int(args[0])
		}
		if len(args) > 1 && args[1] > 0 && int(args[1]) <= p.bottom {
			p.top = int(args[1]) - 1
		}
		if len(args) > 2 && int(args[2]) > p.top && int(args[2]) <= p.bottom {
			p.bottom = int(args[2])
		}
		for i := 3; i < len(args); i++ {
			if args[i] > 0 {
				p.vtabs[int(args[i])-1] = true
			}
		}
	case 0xc6: // Line density does not affect a text spool.
	default:
		return ErrNotSupported
	}
	return nil
}
