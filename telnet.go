package kalium3270

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"time"
)

// Telnet commands and options.
const (
	tnSE, tnBRK, tnIP, tnAO, tnSB           = 240, 243, 244, 245, 250
	tnWILL, tnWONT, tnDO, tnDONT, tnIAC     = 251, 252, 253, 254, 255
	tnEOR                                   = 239
	optBinary, optTType, optEOR, optTN3270E = 0, 24, 25, 40
	ttypeIS, ttypeSEND                      = 0, 1
)

// TN3270E (RFC 2355).
const (
	eConnect, eDeviceType, eFunctions, eIS, eReason, eReject, eRequest, eSend = 1, 2, 3, 4, 5, 6, 7, 8

	funcBindImage, funcResponses, funcSysReq = 0, 2, 4

	dt3270, dtResponse, dtUnbind, dtSSCP = 0, 2, 4, 7

	rspErrorOnly, rspAlways  = 1, 2
	rspPositive, rspNegative = 0, 1
	headerLen                = 5
)

var functions = []byte{funcBindImage, funcResponses, funcSysReq}

// Limits on what an untrusted host can make us buffer.
const (
	maxRecord = 128 << 10
	maxSub    = 1 << 10
)

const writeTimeout = 30 * time.Second

var errTooLong = errors.New("kalium3270: host data exceeds size limit")

// in3270 reports whether negotiation is complete and records are 3270 traffic.
func (s *Session) in3270() bool {
	if s.us[optTN3270E] {
		return s.functionsDone
	}
	return s.sentTType && s.us[optBinary] && s.them[optBinary] && s.us[optEOR] && s.them[optEOR]
}

// read is the reader goroutine.
func (s *Session) read() error {
	var rec []byte
	data := func(b byte) error {
		if !s.in3270() {
			return nil // NVT text before negotiation is discarded
		}
		if len(rec) >= maxRecord {
			return errTooLong
		}
		rec = append(rec, b)
		return nil
	}
	for {
		b, err := s.br.ReadByte()
		if err != nil {
			return err
		}
		if b != tnIAC {
			if err := data(b); err != nil {
				return err
			}
			continue
		}
		cmd, err := s.br.ReadByte()
		if err != nil {
			return err
		}
		switch cmd {
		case tnIAC:
			err = data(tnIAC)
		case tnEOR:
			if s.in3270() {
				err = s.record(rec)
			}
			rec = rec[:0]
		case tnSB:
			var sub []byte
			if sub, err = s.subnegotiation(); err == nil {
				err = s.sub(sub)
			}
		case tnDO, tnDONT, tnWILL, tnWONT:
			var opt byte
			if opt, err = s.br.ReadByte(); err == nil {
				err = s.option(cmd, opt)
			}
		}
		if err != nil {
			return err
		}
		if s.in3270() {
			s.readyOnce.Do(func() { close(s.ready) })
		}
	}
}

func (s *Session) subnegotiation() (sub []byte, err error) {
	for {
		b, err := s.br.ReadByte()
		if err != nil {
			return nil, err
		}
		if b == tnIAC {
			if b, err = s.br.ReadByte(); err != nil {
				return nil, err
			}
			if b == tnSE {
				return sub, nil
			}
		}
		if len(sub) >= maxSub {
			return nil, errTooLong
		}
		sub = append(sub, b)
	}
}

// option answers only state changes, so negotiation cannot loop.
func (s *Session) option(cmd, opt byte) error {
	switch cmd {
	case tnDO:
		switch opt {
		case optBinary, optTType, optEOR, optTN3270E:
			if s.us[opt] {
				return nil
			}
			s.setUs(opt, true)
			return s.raw(tnIAC, tnWILL, opt)
		}
		return s.raw(tnIAC, tnWONT, opt)
	case tnDONT:
		if s.us[opt] {
			s.setUs(opt, false)
			return s.raw(tnIAC, tnWONT, opt)
		}
	case tnWILL:
		if opt == optBinary || opt == optEOR {
			if s.them[opt] {
				return nil
			}
			s.them[opt] = true
			return s.raw(tnIAC, tnDO, opt)
		}
		return s.raw(tnIAC, tnDONT, opt)
	case tnWONT:
		if s.them[opt] {
			s.them[opt] = false
			return s.raw(tnIAC, tnDONT, opt)
		}
	}
	return nil
}

func (s *Session) setUs(opt byte, on bool) {
	s.us[opt] = on
	if opt == optTN3270E {
		s.mu.Lock()
		s.tn3270e = on
		if !on {
			s.responses, s.sysReq, s.functionsDone = false, false, false
		}
		s.mu.Unlock()
	}
}

func (s *Session) sendSub(parts ...[]byte) error {
	out := []byte{tnIAC, tnSB}
	out = append(out, bytes.ReplaceAll(slices.Concat(parts...), []byte{tnIAC}, []byte{tnIAC, tnIAC})...)
	return s.raw(append(out, tnIAC, tnSE)...)
}

func (s *Session) sub(b []byte) error {
	if len(b) >= 2 && b[0] == optTType && b[1] == ttypeSEND && s.us[optTType] {
		name := fmt.Sprintf("IBM-3279-%d-E", s.model)
		if s.requestedLU != "" {
			name += "@" + s.requestedLU
		}
		s.sentTType = true
		return s.sendSub([]byte{optTType, ttypeIS}, []byte(name))
	}
	if len(b) < 3 || b[0] != optTN3270E || !s.us[optTN3270E] {
		return nil
	}
	switch {
	case b[1] == eSend && b[2] == eDeviceType:
		s.functionsDone = false
		parts := [][]byte{{optTN3270E, eDeviceType, eRequest}, fmt.Appendf(nil, "IBM-3278-%d-E", s.model)}
		if s.requestedLU != "" {
			parts = append(parts, []byte{eConnect}, []byte(s.requestedLU))
		}
		return s.sendSub(parts...)
	case b[1] == eDeviceType && b[2] == eIS:
		if _, lu, ok := bytes.Cut(b[3:], []byte{eConnect}); ok {
			s.mu.Lock()
			s.lu = printable(lu)
			s.mu.Unlock()
		}
		return s.sendSub([]byte{optTN3270E, eFunctions, eRequest}, functions)
	case b[1] == eDeviceType && b[2] == eReject:
		reason := -1
		if len(b) >= 5 && b[3] == eReason {
			reason = int(b[4])
		}
		return fmt.Errorf("kalium3270: host rejected the device type or LU name (RFC 2355 reason %d)", reason)
	case b[1] == eFunctions && (b[2] == eIS || b[2] == eRequest):
		var agreed []byte
		for _, f := range functions {
			if bytes.IndexByte(b[3:], f) >= 0 {
				agreed = append(agreed, f)
			}
		}
		if b[2] == eRequest {
			// Accept a list we fully support; otherwise counter with the overlap.
			if len(agreed) != len(b[3:]) {
				return s.sendSub([]byte{optTN3270E, eFunctions, eRequest}, agreed)
			}
			if err := s.sendSub([]byte{optTN3270E, eFunctions, eIS}, agreed); err != nil {
				return err
			}
		}
		s.mu.Lock()
		s.responses = slices.Contains(agreed, funcResponses)
		s.sysReq = slices.Contains(agreed, funcSysReq)
		s.mu.Unlock()
		s.functionsDone = true
	}
	return nil
}

// printable drops anything but printable ASCII from a host-supplied name.
func printable(b []byte) string {
	out := make([]byte, 0, 32)
	for _, c := range b {
		if c > ' ' && c < 0x7f && len(out) < 32 {
			out = append(out, c)
		}
	}
	return string(out)
}

// record handles one EOR-terminated record from the host.
func (s *Session) record(rec []byte) error {
	e := s.us[optTN3270E]
	var dataType, rspFlag byte
	var seq uint16
	if e {
		if len(rec) < headerLen {
			return nil
		}
		dataType, rspFlag, seq = rec[0], rec[2], binary.BigEndian.Uint16(rec[3:])
		rec = rec[headerLen:]
	}
	var reply []byte
	var err error
	s.mu.Lock()
	responses := s.responses
	switch dataType {
	case dt3270:
		reply, err = s.screen.apply(rec)
	case dtSSCP:
		s.screen.writeSSCP(rec)
	case dtUnbind:
		s.screen.sscp, s.screen.lock = false, LockSystem
	}
	s.mu.Unlock()
	s.changed()

	// A bad record gets a negative response, not a disconnect.
	if responses && dataType == dt3270 && (rspFlag == rspAlways || rspFlag == rspErrorOnly && err != nil) {
		flag := byte(rspPositive)
		if err != nil {
			flag = rspNegative
		}
		// Data byte 0 is DEVICE-END when positive, COMMAND-REJECT when negative.
		if err := s.send([]byte{dtResponse, 0, flag, byte(seq >> 8), byte(seq)}, []byte{0}); err != nil {
			return err
		}
	}
	if reply != nil {
		return s.sendData(dt3270, reply)
	}
	return nil
}

// sendData sends one record, adding the TN3270E header when negotiated.
func (s *Session) sendData(dataType byte, payload []byte) error {
	return s.send([]byte{dataType, 0, 0}, payload)
}

// send writes header+payload as a record. A 3-byte header gets the next
// sequence number; a 5-byte header is sent as is.
func (s *Session) send(header, payload []byte) error {
	s.wmu.Lock() // held across numbering and writing so sequence numbers stay in order
	defer s.wmu.Unlock()
	s.mu.Lock()
	e := s.tn3270e
	if len(header) < headerLen {
		var n uint16
		if s.responses {
			n = s.seq
			s.seq++
		}
		header = binary.BigEndian.AppendUint16(header, n)
	}
	s.mu.Unlock()
	rec := payload
	if e {
		rec = append(header, payload...)
	}
	out := bytes.ReplaceAll(rec, []byte{tnIAC}, []byte{tnIAC, tnIAC})
	return s.write(append(slices.Clip(out), tnIAC, tnEOR))
}

func (s *Session) raw(b ...byte) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	return s.write(b)
}

// write requires wmu.
func (s *Session) write(b []byte) error {
	if err := s.conn.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		return err
	}
	_, err := s.conn.Write(b)
	return err
}
