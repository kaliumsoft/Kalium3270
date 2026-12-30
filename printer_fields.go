package kalium3270

import "encoding/binary"

func (p *printerState) structured(data []byte) ([]byte, error) {
	var reply []byte
	for len(data) > 0 {
		if len(data) < 3 {
			return nil, errData
		}
		n := int(binary.BigEndian.Uint16(data))
		if n == 0 {
			n = len(data)
		}
		if n < 3 || n > len(data) {
			return nil, errData
		}
		field := data[:n]
		data = data[n:]
		body := field[3:]
		switch field[2] {
		case sfReadPartition:
			if len(body) < 2 || body[0] != 0xff || body[1] != 2 && body[1] != 3 {
				return nil, errData
			}
			var want []byte
			if body[1] == 3 {
				if len(body) < 3 {
					return nil, errData
				}
				if body[2]&0xc0 == 0 {
					want = body[3:]
				}
			}
			if reply == nil {
				reply = p.query(want)
			}
		case sfOutbound3270:
			if len(body) < 2 || body[0] != 0 {
				return nil, errData
			}
			if body[1] != cmdW && body[1] != cmdEW && body[1] != cmdEWA && body[1] != cmdEAU {
				return nil, errData
			}
			if _, err := p.ds(body[1:]); err != nil {
				return nil, err
			}
		case sfEraseReset:
			if len(body) != 1 {
				return nil, errData
			}
			if err := p.flush3270(); err != nil {
				return nil, err
			}
		case sfSetReplyMode:
			if len(body) < 2 || body[0] != 0 || body[1] != 0 {
				return nil, ErrNotSupported
			}
		default:
			return nil, ErrNotSupported
		}
	}
	return reply, nil
}

func (p *printerState) query(want []byte) []byte {
	// Advertise only printer capabilities that this text spool actually implements.
	codes := []byte{qrSummary, qrUsable, qrCharsets}
	id := (&screen{cp: p.cp}).characterSetID()
	if id == 0 {
		codes = codes[:2]
	}
	charset := []byte{0x82, 0, 9, 12, 0, 0, 0, 0, 7, 0, 0x10, 0, byte(id >> 24), byte(id >> 16), byte(id >> 8), byte(id), 1, 0, 0xf1, 3, 0xc3, 1, 0x36}
	bodies := map[byte][]byte{
		qrSummary:  codes,
		qrUsable:   {1, 0, 0, 132, 0, 124, 1, 0, 10, 2, 0xe5, 0, 2, 0, 0x6f, 9, 12, 0x3f, 0xf0},
		qrCharsets: charset,
	}
	out := []byte{aidSF}
	for _, c := range codes {
		include := want == nil
		for _, v := range want {
			if v == c {
				include = true
			}
		}
		if include {
			out = binary.BigEndian.AppendUint16(out, uint16(len(bodies[c])+4))
			out = append(out, sfQueryReply, c)
			out = append(out, bodies[c]...)
		}
	}
	if len(out) == 1 {
		out = append(out, 0, 4, sfQueryReply, qrNull)
	}
	return out
}
