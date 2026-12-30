package kalium3270

func (p *printerState) ds(rec []byte) ([]byte, error) {
	if len(rec) == 0 {
		return nil, nil
	}
	switch rec[0] {
	case cmdEAU, cmdEAULocal:
		return nil, p.flush3270()
	case cmdEW, cmdEWLocal, cmdEWA, cmdEWALocal:
		if err := p.flush3270(); err != nil {
			return nil, err
		}
	case cmdW, cmdWLocal:
	case cmdWSF, cmdWSFLocal:
		// Reuse the bounded structured-field parser for capability queries and
		// outbound printer writes, without pretending to be an interactive display.
		return p.structured(rec[1:])
	case 3:
		return nil, nil
	default:
		return nil, errData
	}
	if len(rec) < 2 {
		return nil, errData
	}
	if p.page == nil {
		p.page = make([]cell, 16384)
	}
	width := [4]int{0, 40, 64, 80}[(rec[1]>>4)&3]
	if p.used > 0 && width != p.dsWidth {
		if err := p.flush3270(); err != nil {
			return nil, err
		}
	}
	p.dsWidth = width
	address := p.address
	var attr cell
	put := func(c cell) {
		p.page[address] = c
		address = (address + 1) % len(p.page)
		p.used = max(p.used, address)
		if address == 0 {
			p.used = len(p.page)
		}
	}
	data := rec[2:]
	for i := 0; i < len(data); {
		b := data[i]
		i++
		next := func(n int) []byte {
			if len(data)-i < n {
				return nil
			}
			d := data[i : i+n]
			i += n
			return d
		}
		switch b {
		case orderSBA:
			d := next(2)
			if d == nil {
				return nil, errData
			}
			a := decodeAddress(d[0], d[1])
			if a >= len(p.page) {
				return nil, errData
			}
			if width != 0 || a > address {
				address = a
			}
		case orderSF:
			d := next(1)
			if d == nil {
				return nil, errData
			}
			put(cell{isFA: true, fa: d[0] & 63})
		case orderSFE, orderMF:
			d := next(1)
			if d == nil {
				return nil, errData
			}
			pairs := next(2 * int(d[0]))
			if pairs == nil {
				return nil, errData
			}
			c := cell{isFA: true}
			if b == orderMF {
				c = p.page[address]
				if !c.isFA {
					return nil, errData
				}
			}
			for j := 0; j < len(pairs); j += 2 {
				setAttr(&c, pairs[j], pairs[j+1])
			}
			put(c)
		case orderSA:
			d := next(2)
			if d == nil {
				return nil, errData
			}
			if d[0] != xaField {
				setAttr(&attr, d[0], d[1])
			}
		case orderRA:
			d := next(3)
			if d == nil {
				return nil, errData
			}
			stop := decodeAddress(d[0], d[1])
			if stop >= len(p.page) {
				return nil, errData
			}
			c := attr
			c.ch = d[2]
			if c.ch == orderGE {
				x := next(1)
				if x == nil {
					return nil, errData
				}
				c.ch, c.ge = x[0], true
			}
			for {
				put(c)
				if address == stop {
					break
				}
			}
		case orderEUA:
			d := next(2)
			if d == nil {
				return nil, errData
			}
			stop := decodeAddress(d[0], d[1])
			if stop >= len(p.page) {
				return nil, errData
			}
			for {
				put(cell{})
				if address == stop {
					break
				}
			}
		case orderGE:
			d := next(1)
			if d == nil {
				return nil, errData
			}
			c := attr
			c.ch, c.ge = d[0], true
			put(c)
		case orderIC, orderPT:
		default:
			c := attr
			c.ch = b
			put(c)
		}
	}
	p.address = address
	p.active = true
	if rec[1]&8 != 0 {
		return nil, p.flush3270()
	}
	return nil, nil
}

func (p *printerState) flush3270() error {
	if p.used == 0 {
		return nil
	}
	used := p.used
	p.used, p.address = 0, 0
	hidden := false
	var field cell
	for i := used - 1; i >= 0; i-- {
		if p.page[i].isFA {
			field = p.page[i]
			hidden = field.fa&faDisplay == faDisplay
			break
		}
	}
	decoder := screen{cp: p.cp}
	for i := 0; i < used; i++ {
		c := p.page[i]
		if c.isFA {
			field = c
			hidden = c.fa&faDisplay == faDisplay
		}
		if p.dsWidth == 0 {
			if c.isFA || hidden || c.ch == 0 {
				continue
			}
			switch c.ch {
			case 0x0c:
				if err := p.formfeed(); err != nil {
					return err
				}
				continue
			case 0x0d:
				p.pos = p.left
				continue
			case 0x15:
				if err := p.flushLine(true, true); err != nil {
					return err
				}
				continue
			case 0x19:
				clear(p.page)
				return p.endJob()
			}
		}
		r := ' '
		if !c.isFA && !hidden {
			if c.cs == 0 {
				c.cs = field.cs
			}
			r = decoder.decode(c)
		}
		if err := p.put(r); err != nil {
			return err
		}
		if p.dsWidth != 0 && (i+1)%p.dsWidth == 0 {
			if err := p.flushLine(true, true); err != nil {
				return err
			}
		}
	}
	if p.dsWidth != 0 && used%p.dsWidth != 0 {
		if err := p.flushLine(true, true); err != nil {
			return err
		}
	}
	clear(p.page)
	return nil
}
