package kalium3270

import (
	"encoding/binary"
	"errors"
	"slices"
)

// Commands, as SNA codes and non-SNA equivalents.
const (
	cmdW, cmdWLocal     = 0xf1, 0x01
	cmdEW, cmdEWLocal   = 0xf5, 0x05
	cmdEWA, cmdEWALocal = 0x7e, 0x0d
	cmdEAU, cmdEAULocal = 0x6f, 0x0f
	cmdRB, cmdRBLocal   = 0xf2, 0x02
	cmdRM, cmdRMLocal   = 0xf6, 0x06
	cmdRMA, cmdRMALocal = 0x6e, 0x0e
	cmdWSF, cmdWSFLocal = 0xf3, 0x11
)

// Orders.
const (
	orderPT  = 0x05
	orderGE  = 0x08
	orderSBA = 0x11
	orderEUA = 0x12
	orderIC  = 0x13
	orderSF  = 0x1d
	orderSA  = 0x28
	orderSFE = 0x29
	orderMF  = 0x2c
	orderRA  = 0x3c
)

// Extended attribute types.
const (
	xaAll        = 0x00
	xaHighlight  = 0x41
	xaForeground = 0x42
	xaCharset    = 0x43
	xaBackground = 0x45
	xaField      = 0xc0
	xaValidation = 0xc1
	xaOutline    = 0xc2
)

const (
	aidNone   = 0x60
	aidSF     = 0x88
	aidEnter  = 0x7d
	aidClear  = 0x6d
	aidSelect = 0x7e
	aidPA1    = 0x6c
	aidPA2    = 0x6e
	aidPA3    = 0x6b
)

var pfAIDs = [24]byte{0xf1, 0xf2, 0xf3, 0xf4, 0xf5, 0xf6, 0xf7, 0xf8, 0xf9, 0x7a, 0x7b, 0x7c,
	0xc1, 0xc2, 0xc3, 0xc4, 0xc5, 0xc6, 0xc7, 0xc8, 0xc9, 0x4a, 0x4b, 0x4c}

var errData = errors.New("kalium3270: invalid 3270 data stream")

// code6 translates 6-bit values to the graphic bytes used in addresses and attributes.
var code6 = [64]byte{
	0x40, 0xc1, 0xc2, 0xc3, 0xc4, 0xc5, 0xc6, 0xc7, 0xc8, 0xc9, 0x4a, 0x4b, 0x4c, 0x4d, 0x4e, 0x4f,
	0x50, 0xd1, 0xd2, 0xd3, 0xd4, 0xd5, 0xd6, 0xd7, 0xd8, 0xd9, 0x5a, 0x5b, 0x5c, 0x5d, 0x5e, 0x5f,
	0x60, 0x61, 0xe2, 0xe3, 0xe4, 0xe5, 0xe6, 0xe7, 0xe8, 0xe9, 0x6a, 0x6b, 0x6c, 0x6d, 0x6e, 0x6f,
	0xf0, 0xf1, 0xf2, 0xf3, 0xf4, 0xf5, 0xf6, 0xf7, 0xf8, 0xf9, 0x7a, 0x7b, 0x7c, 0x7d, 0x7e, 0x7f,
}

// decodeAddress reads a 14-bit (top bits 00) or 12-bit buffer address.
func decodeAddress(a, b byte) int {
	if a&0xc0 == 0 {
		return int(a)<<8 | int(b)
	}
	return int(a&0x3f)<<6 | int(b&0x3f)
}

func appendAddress(out []byte, p int) []byte {
	if p >= 1<<12 {
		return append(out, byte(p>>8)&0x3f, byte(p))
	}
	return append(out, code6[p>>6], code6[p&0x3f])
}

// apply executes one host record and returns the inbound data it asks for, if any.
func (s *screen) apply(rec []byte) (reply []byte, err error) {
	if s.page != nil && len(rec) > 0 {
		save := *s
		s.buf = append([]cell(nil), s.buf...)
		reply, err = s.execute(rec)
		if err == nil {
			err = s.pairs()
		}
		if err != nil {
			*s = save
			return nil, err
		}
		s.alignCursor()
		return reply, nil
	}
	return s.execute(rec)
}

func (s *screen) execute(rec []byte) (reply []byte, err error) {
	if len(rec) == 0 {
		return nil, nil
	}
	if s.sscp || s.nvt {
		s.erase(false)
	}
	data := rec[1:]
	switch rec[0] {
	case cmdW, cmdWLocal:
		return nil, s.write(data)
	case cmdEW, cmdEWLocal:
		s.erase(false)
		return nil, s.write(data)
	case cmdEWA, cmdEWALocal:
		s.erase(true)
		return nil, s.write(data)
	case cmdEAU, cmdEAULocal:
		s.eraseAllUnprotected()
	case cmdRB, cmdRBLocal:
		return s.readBuffer(), nil
	case cmdRM, cmdRMLocal:
		return s.readModified(false), nil
	case cmdRMA, cmdRMALocal:
		return s.readModified(true), nil
	case cmdWSF, cmdWSFLocal:
		return s.structuredFields(data)
	case 0x03: // no-op
	default:
		return nil, errData
	}
	return nil, nil
}

func (s *screen) eraseAllUnprotected() {
	if s.field(0) < 0 {
		clear(s.buf)
		s.cursor = 0
	} else {
		s.eraseUnprotected(0, 0)
		s.resetMDT(true)
		s.cursor = s.firstInput(len(s.buf) - 1)
	}
	s.lock, s.aid = Unlocked, aidNone
}

// write executes the WCC and orders of a Write command.
func (s *screen) write(data []byte) error {
	if len(data) == 0 {
		return nil
	}
	if s.validation {
		for i := range s.buf {
			s.buf[i].primed = false
		}
	}
	if s.resume > 0 {
		s.cursor = s.resume - 1
		s.resume = 0
	}
	wcc := data[0]
	if wcc&0x40 != 0 {
		s.replyMode, s.replyAttrs = 0, nil
	}
	if wcc&0x01 != 0 {
		s.resetMDT(false)
	}
	err := s.orders(data[1:])
	if wcc&0x04 != 0 {
		s.alarms++
	}
	if wcc&0x02 != 0 {
		s.lock, s.aid = Unlocked, aidNone
	}
	return err
}

// setAttr applies one extended attribute type/value pair; unknown types are ignored.
func setAttr(c *cell, typ, v byte) {
	switch typ {
	case xaAll:
		if c.isFA {
			c.validation, c.outline, c.primed = 0, 0, false
		}
		c.fg, c.bg, c.hl, c.ge, c.cs = 0, 0, 0, false, 0xf0
	case xaHighlight:
		c.hl = v
	case xaForeground:
		c.fg = v
	case xaBackground:
		c.bg = v
	case xaCharset:
		c.cs = v
	case xaValidation:
		c.validation = v & 7
	case xaOutline:
		c.outline = v & 15
	case xaField:
		c.fa = v & 0x3f
	}
}

func (s *screen) orders(d []byte) error {
	addr := s.cursor % len(s.buf)
	var sa cell // character attributes set by SA
	afterData := false
	i := 0
	// next returns the following n bytes, or nil if the record is truncated.
	next := func(n int) []byte {
		if len(d)-i < n {
			return nil
		}
		i += n
		return d[i-n : i]
	}
	address := func() (int, bool) {
		b := next(2)
		if b == nil {
			return 0, false
		}
		p := decodeAddress(b[0], b[1])
		return p, p < len(s.buf)
	}
	// char reads one character, which may be preceded by graphic escape.
	char := func(first byte) (cell, bool) {
		c := sa
		if first == orderGE {
			b := next(1)
			if b == nil {
				return c, false
			}
			c.ge, first = true, b[0]
		}
		c.ch = first
		return c, true
	}
	put := func(c cell) {
		s.buf[addr] = c
		addr = s.inc(addr)
	}
	for i < len(d) {
		b := d[i]
		i++
		data := false
		switch b {
		case orderSBA:
			p, ok := address()
			if !ok {
				return errData
			}
			addr = p
		case orderIC:
			s.resume = 0
			s.cursor = addr
		case orderSF:
			a := next(1)
			if a == nil {
				return errData
			}
			s.formatted = true
			put(cell{isFA: true, fa: a[0] & 0x3f})
		case orderSFE, orderMF:
			n := next(1)
			if n == nil {
				return errData
			}
			pairs := next(2 * int(n[0]))
			if pairs == nil {
				return errData
			}
			c := cell{isFA: true}
			if b == orderMF {
				if c = s.buf[addr]; !c.isFA {
					return errData
				}
			}
			for j := 0; j < len(pairs); j += 2 {
				setAttr(&c, pairs[j], pairs[j+1])
			}
			if c.validation != 0 {
				s.validation = true
			}
			c.ge = false
			s.formatted = true
			put(c)
		case orderSA:
			p := next(2)
			if p == nil {
				return errData
			}
			if p[0] != xaField && p[0] != xaValidation && p[0] != xaOutline {
				setAttr(&sa, p[0], p[1])
			}
		case orderPT:
			if s.buf[addr].isFA && s.buf[addr].fa&faProtected == 0 {
				addr = s.inc(addr)
				break
			}
			target := 0
			for p := addr; p < len(s.buf); p++ {
				if s.buf[p].isFA && s.buf[p].fa&faProtected == 0 {
					target = s.inc(p)
					break
				}
			}
			// After data, PT also nulls the rest of the field being left.
			if afterData {
				for p := addr; p < len(s.buf) && !s.buf[p].isFA; p++ {
					s.buf[p] = cell{}
				}
			}
			addr = target
		case orderRA:
			stop, ok := address()
			first := next(1)
			if !ok || first == nil {
				return errData
			}
			if s.page != nil && (sa.cs == 0xf8 || sa.cs == 0 && s.wideAt(addr)) && first[0] != so && first[0] != si {
				second := next(1)
				if second == nil || ((stop-addr+len(s.buf))%len(s.buf))%2 != 0 || stop == addr && len(s.buf)%2 != 0 {
					return errData
				}
				for {
					c := sa
					c.ch = first[0]
					put(c)
					c.ch = second[0]
					put(c)
					if addr == stop {
						break
					}
				}
				break
			}
			c, ok := char(first[0])
			if !ok {
				return errData
			}
			for {
				put(c)
				if addr == stop {
					break
				}
			}
		case orderEUA:
			stop, ok := address()
			if !ok {
				return errData
			}
			s.eraseUnprotected(addr, stop)
			addr = stop
		default:
			c, ok := char(b)
			if !ok {
				return errData
			}
			put(c)
			data = true
		}
		afterData = data
	}
	return nil
}

// writeSSCP displays unformatted SSCP-LU data.
func (s *screen) writeSSCP(d []byte) {
	if !s.sscp {
		s.erase(false)
		s.sscp = true
	}
	for _, b := range d {
		switch {
		case b == 0x0d:
			s.cursor -= s.cursor % s.cols
		case b == 0x25:
			s.nvtLinefeed()
		case b == 0x0c:
			clear(s.buf)
			s.cursor = 0
		case b == 0x05:
			s.cursor = s.cursor/s.cols*s.cols + min((s.cursor%s.cols/8+1)*8, s.cols-1)
		case b == 0x15: // new line
			s.cursor -= s.cursor % s.cols
			s.nvtLinefeed()
		case b >= 0x40 || b == 0:
			s.buf[s.cursor] = cell{ch: b}
			if s.cursor == len(s.buf)-1 {
				s.cursor -= s.cols - 1
				s.nvtLinefeed()
			} else {
				s.cursor++
			}
		}
	}
	s.sscpStart = s.cursor
	s.lock = Unlocked
}

func (s *screen) sscpInput() (out []byte) {
	for p := s.sscpStart; p != s.cursor; p = s.inc(p) {
		if s.buf[p].ch != 0 {
			out = append(out, s.buf[p].ch)
		}
	}
	return out
}

// appendChar appends a buffer character for a read reply, with SA orders for
// attribute changes in character reply mode.
func (s *screen) appendChar(out []byte, c cell, cur *cell) []byte {
	if s.replyMode == 2 {
		for _, a := range []struct {
			typ, v byte
			cur    *byte
		}{{xaHighlight, c.hl, &cur.hl}, {xaForeground, c.fg, &cur.fg}, {xaBackground, c.bg, &cur.bg}, {xaCharset, c.cs, &cur.cs}} {
			if a.v != *a.cur && slices.Contains(s.replyAttrs, a.typ) {
				*a.cur = a.v
				out = append(out, orderSA, a.typ, a.v)
			}
		}
	}
	if c.ge {
		out = append(out, orderGE)
	}
	return append(out, c.ch)
}

func (s *screen) readBuffer() []byte {
	out := appendAddress([]byte{s.aid}, s.cursor)
	var cur cell
	for _, c := range s.buf {
		switch {
		case !c.isFA:
			out = s.appendChar(out, c, &cur)
		case s.replyMode == 0:
			out = append(out, orderSF, code6[c.fa])
		default:
			pairs := []byte{xaField, code6[c.fa]}
			for _, a := range [][2]byte{{xaValidation, c.validation}, {xaOutline, c.outline}, {xaHighlight, c.hl}, {xaForeground, c.fg}, {xaBackground, c.bg}, {xaCharset, c.cs}} {
				if a[1] != 0 {
					pairs = append(pairs, a[0], a[1])
				}
			}
			out = append(append(out, orderSFE, byte(len(pairs)/2)), pairs...)
		}
	}
	return out
}

// readModified builds the inbound data for the current AID. all is Read Modified All.
func (s *screen) readModified(all bool) []byte {
	if s.nullSpace {
		s.normalizeNulls()
	}
	out := []byte{s.aid}
	if !all && (s.aid == aidClear || s.aid == aidPA1 || s.aid == aidPA2 || s.aid == aidPA3) {
		return out // short read
	}
	if s.aid == 0xf0 {
		out = []byte{1, 0x6c, 0x61, 2}
	} else {
		out = appendAddress(out, s.cursor)
	}
	var cur cell
	formatted, modified := false, false
	first := 0
	for i, c := range s.buf {
		if c.isFA {
			first, formatted = i, true
			break
		}
	}
	// Start at the first attribute so a field wrapping past the end stays whole.
	for n, p := 0, first; n < len(s.buf); n, p = n+1, s.inc(p) {
		c := s.buf[p]
		if c.isFA {
			if modified = c.fa&faMDT != 0; modified {
				out = appendAddress(append(out, orderSBA), s.inc(p))
			}
		} else if c.ch != 0 && (modified || !formatted) && (all || s.aid != aidSelect) {
			out = s.appendChar(out, c, &cur)
		}
	}
	return out
}

// Structured field IDs and query reply codes.
const (
	sfReadPartition = 0x01
	sfEraseReset    = 0x03
	sfSetReplyMode  = 0x09
	sfOutbound3270  = 0x40
	sfQueryReply    = 0x81

	qrSummary   = 0x80
	qrUsable    = 0x81
	qrCharsets  = 0x85
	qrColor     = 0x86
	qrHighlight = 0x87
	qrReplyMode = 0x88
	qrDDM       = 0x95
	qrImplicit  = 0xa6
	qrNull      = 0xff
)

// structuredFields processes a WSF command. At most one reply is returned per
// record, so a host cannot make us amplify its input.
func (s *screen) structuredFields(d []byte) (reply []byte, err error) {
	for len(d) > 0 {
		if len(d) < 3 {
			return reply, errData
		}
		n := int(binary.BigEndian.Uint16(d))
		if n == 0 {
			n = len(d)
		}
		if n < 3 || n > len(d) {
			return reply, errData
		}
		id, body := d[2], d[3:n]
		d = d[n:]
		switch id {
		case sfReadPartition:
			if len(body) < 2 {
				return reply, errData
			}
			if reply != nil {
				continue
			}
			switch body[1] {
			case 0x02: // Query
				reply = s.queryReply(nil)
			case 0x03: // Query List
				if len(body) < 3 {
					return reply, errData
				}
				if body[2]&0xc0 == 0 {
					reply = s.queryReply(append([]byte{}, body[3:]...))
				} else {
					reply = s.queryReply(nil)
				}
			case cmdRB:
				reply = s.readBuffer()
			case cmdRM:
				reply = s.readModified(false)
			case cmdRMA:
				reply = s.readModified(true)
			default:
				return reply, errData
			}
		case sfEraseReset:
			if len(body) < 1 {
				return reply, errData
			}
			s.erase(body[0]&0x80 != 0)
		case sfSetReplyMode:
			if len(body) < 2 || body[1] > 2 {
				return reply, errData
			}
			s.replyMode, s.replyAttrs = body[1], nil
			// Keep only known types: this list is scanned for every cell read.
			for _, a := range []byte{xaHighlight, xaForeground, xaBackground, xaCharset} {
				if slices.Contains(body[2:], a) {
					s.replyAttrs = append(s.replyAttrs, a)
				}
			}
		case sfOutbound3270:
			if len(body) < 2 {
				return reply, errData
			}
			// Only these may be nested; in particular not another WSF.
			switch body[1] {
			case cmdW, cmdEW, cmdEWA, cmdEAU:
				if _, err := s.apply(body[1:]); err != nil {
					return reply, err
				}
			default:
				return reply, errData
			}
		}
	}
	return reply, nil
}

// queryReply builds the Query Reply; a nil want means everything.
func (s *screen) queryReply(want []byte) []byte {
	codes := []byte{qrSummary, qrUsable, 0x84}
	if s.characterSetID() != 0 {
		codes = append(codes, qrCharsets)
	}
	codes = append(codes, qrColor, qrHighlight, qrReplyMode, 0x8a, 0x8c, qrDDM, qrImplicit)
	u16 := func(v int) (byte, byte) { return byte(v >> 8), byte(v) }
	wh, wl := u16(s.maxCols)
	hh, hl := u16(s.maxRows)
	sh, sl := u16(s.maxRows * s.maxCols)
	replies := map[byte][]byte{
		qrSummary: codes,
		0x84:      {maxPartitions - 1, 0x3f, 0xff, 0},
		// 12/14-bit addressing; size in cells; cell dimensions of a 3279-2.
		qrUsable: {0x01, 0x00, wh, wl, hh, hl, 0x01, 0x00, 0x0a, 0x02, 0xe5, 0x00, 0x02, 0x00, 0x6f, 0x09, 0x0c, sh, sl},
		qrColor: {0x00, 0x08, 0x00, 0xf4, 0xf1, 0xf1, 0xf2, 0xf2, 0xf3, 0xf3,
			0xf4, 0xf4, 0xf5, 0xf5, 0xf6, 0xf6, 0xf7, 0xf7},
		qrHighlight: {0x04, 0x00, 0xf0, 0xf1, 0xf1, 0xf2, 0xf2, 0xf4, 0xf4},
		qrReplyMode: {0x00, 0x01, 0x02},
		0x8a:        {7},
		0x8c:        {0, 0x80, 1, 1, 1, 1},
		qrDDM:       {0, 0, byte(transferBuffer >> 8), byte(transferBuffer & 255), byte(transferBuffer >> 8), byte(transferBuffer & 255), 1, 1},
		qrImplicit:  {0x00, 0x00, 0x0b, 0x01, 0x00, byte(s.defaultCols >> 8), byte(s.defaultCols), byte(s.defaultRows >> 8), byte(s.defaultRows), wh, wl, hh, hl},
	}
	id := s.characterSetID()
	replies[qrCharsets] = []byte{0x82, 0x00, 0x09, 0x0c, 0, 0, 0, 0, 7,
		0, 0x10, 0, byte(id >> 24), byte(id >> 16), byte(id >> 8), byte(id),
		1, 0, 0xf1, 0x03, 0xc3, 0x01, 0x36}
	if s.page != nil {
		codes = append(codes, 0x91)
		replies[qrSummary] = codes
		replies[qrCharsets] = s.charsetReply()
		replies[0x91] = []byte{0, 3, 1, 0x80, 3, 2, 1}
	}
	out := []byte{aidSF}
	add := func(code byte, body []byte) {
		out = binary.BigEndian.AppendUint16(out, uint16(len(body)+4))
		out = append(append(out, sfQueryReply, code), body...)
	}
	for _, c := range codes {
		if want == nil || slices.Contains(want, c) {
			add(c, replies[c])
		}
	}
	if len(out) == 1 {
		add(qrNull, nil)
	}
	return out
}
