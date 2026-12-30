package kalium3270

import "encoding/binary"

// nextField splits one length-prefixed field from data, validating its bounds.
// Both the envelope preflight and the decode pass reuse this single decoder so
// they can never disagree about which bytes belong to a transfer.
func nextField(data []byte) (field []byte, rest []byte, err error) {
	if len(data) < 3 {
		return nil, nil, errData
	}
	n := int(binary.BigEndian.Uint16(data))
	if n == 0 {
		n = len(data)
	}
	if n < 3 || n > len(data) {
		return nil, nil, errData
	}
	return data[:n], data[n:], nil
}

// process3270 is called under wmu. Caller I/O must run outside the screen mutex.
func (s *Session) process3270(rec []byte) ([]byte, error) {
	s.mu.Lock()
	t := s.transfer
	s.mu.Unlock()
	if len(rec) == 0 {
		return nil, nil
	}
	if t != nil && (rec[0] == cmdRM || rec[0] == cmdRMLocal) && t.lastReply != nil && t.Protocol() == "DFT" {
		return t.lastReply, nil
	}
	if rec[0] == cmdWSF || rec[0] == cmdWSFLocal {
		// Validate the envelope before caller I/O; reject ambiguous multi-request
		// transfers before consuming a source block or duplicating a download.
		requests := 0
		for data := rec[1:]; len(data) != 0; {
			field, rest, err := nextField(data)
			if err != nil {
				return nil, err
			}
			// Set Cursor (D04511) and Insert (D04711) ask for nothing; TK5 sends them with Get and Data Insert.
			if field[2] == 0xd0 && !(len(field) > 4 && (field[3] == 0x45 || field[3] == 0x47) && field[4] == 0x11) {
				requests++
				if requests > 1 {
					return nil, errData
				}
			}
			data = rest
		}
		// Second pass decodes each field, reusing the same length decoder so the
		// two passes cannot drift about which bytes belong to a transfer.
		var reply []byte
		for data := rec[1:]; len(data) != 0; {
			field, rest, err := nextField(data)
			if err != nil {
				return reply, err
			}
			data = rest
			var out []byte
			if field[2] == 0xd0 {
				if t != nil {
					out = t.dft(field)
				} else if len(field) == 5 && binary.BigEndian.Uint16(field[3:]) == 0x4112 {
					out = dftReply(0x4109, nil)
				} else {
					out = dftError(0x0012, 0x0100)
				}
			} else {
				s.mu.Lock()
				out, err = s.routeSF(field)
				s.mu.Unlock()
			}
			if err != nil {
				return reply, err
			}
			if out != nil {
				if reply == nil {
					reply = out
				} else {
					if reply[0] != aidSF || out[0] != aidSF || len(reply) > 65536 || len(out) > 65536 || len(reply)+len(out)-1 > maxRecord {
						return nil, errData
					}
					reply = append(reply, out[1:]...)
				}
			}
		}
		return reply, nil
	}
	s.mu.Lock()
	if len(rec) > 0 && (rec[0] == cmdEW || rec[0] == cmdEWA || rec[0] == cmdEWLocal || rec[0] == cmdEWALocal) {
		s.implicit()
	}
	reply, err := s.screen.apply(rec)
	s.screen.pan()
	reply = s.screen.inbound(reply)
	var raw []byte
	if err == nil && t != nil && len(s.screen.buf) == 1920 && s.screen.buf[1919].isFA && s.screen.buf[1919].fa&(faProtected|faNumeric) == faProtected|faNumeric {
		raw = make([]byte, 1920)
		for i, c := range s.screen.buf {
			raw[i] = c.ch
		}
	}
	if t != nil && raw == nil && s.screen.lock == Unlocked {
		t.mu.Lock()
		aborting := t.aborting
		t.mu.Unlock()
		if aborting && s.transfer == t {
			s.transfer = nil
		}
	}
	s.mu.Unlock()
	if raw != nil {
		out := t.cut(raw)
		if out != nil {
			s.mu.Lock()
			s.screen.lock = LockSystem
			s.screen.aid = out[0]
			s.mu.Unlock()
		}
		return out, nil
	}
	return reply, err
}
