package kalium3270

import "errors"

// printRecord runs under wmu, outside the screen mutex. Output failures are
// reported to the host before ending the session, so lost print data is visible.
func (s *Session) printRecord(kind, flag byte, seq uint16, data []byte, extended bool) error {
	p := s.printer
	var reply []byte
	var err error
	switch kind {
	case dt3270:
		if extended && !p.dsEnabled {
			err = ErrNotSupported
		} else {
			reply, err = p.ds(data)
		}
	case dtSCS:
		if !extended || !p.scsEnabled {
			err = ErrNotSupported
		} else {
			err = p.scs(data)
		}
	case dtBind:
		if len(data) == 0 || data[0] != 0x31 {
			err = errData
		}
	case dtUnbind, dtPrintEOJ:
		err = p.endJob()
	case dtResponse:
		return nil
	default:
		err = ErrNotSupported
	}
	if err != nil {
		p.failure = err
		if !errors.Is(err, errData) && !errors.Is(err, ErrNotSupported) && !errors.Is(err, errTooLong) {
			err = errors.Join(ErrPrinterOutput, err)
		}
	}
	s.mu.Lock()
	responses := s.responses
	s.mu.Unlock()
	if !extended {
		status, reason := byte(2), byte(0)
		if err != nil {
			status, reason = 4, 0x10
			if errors.Is(err, errData) || errors.Is(err, ErrNotSupported) || errors.Is(err, errTooLong) {
				reason = 0x20
			}
		}
		if e := s.sendLocked([]byte{0, 0, 0}, []byte{1, 0x6c, 0xd9, status, reason}); e != nil {
			return e
		}
	} else if responses && (flag == rspAlways || flag == rspErrorOnly && err != nil || (kind == dtPrintEOJ || kind == dtUnbind || kind == dtBind) && flag != 0) {
		rsp, reason := byte(rspPositive), byte(0)
		if err != nil {
			rsp, reason = rspNegative, 1
			if errors.Is(err, errData) || errors.Is(err, ErrNotSupported) || errors.Is(err, errTooLong) {
				reason = 0
			}
		}
		if e := s.sendLocked([]byte{dtResponse, 0, rsp, byte(seq >> 8), byte(seq)}, []byte{reason}); e != nil {
			return e
		}
	}
	if err != nil {
		return err
	}
	if reply != nil {
		return s.sendLocked([]byte{dt3270, 0, 0}, reply)
	}
	return nil
}
