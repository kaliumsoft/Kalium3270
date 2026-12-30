package kalium3270

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"slices"
	"time"
)

// Telnet commands and options.
const (
	tnSE, tnBRK, tnIP, tnAO, tnSB                                         = 240, 243, 244, 245, 250
	tnWILL, tnWONT, tnDO, tnDONT, tnIAC                                   = 251, 252, 253, 254, 255
	tnEOR                                                                 = 239
	optBinary, optEcho, optSGA, optTType, optEOR, optTN3270E, optStartTLS = 0, 1, 3, 24, 25, 40, 46
	ttypeIS, ttypeSEND                                                    = 0, 1
)

// TN3270E (RFC 2355).
const (
	eConnect, eDeviceType, eFunctions, eIS, eReason, eReject, eRequest, eSend = 1, 2, 3, 4, 5, 6, 7, 8

	funcBindImage, funcDataStream, funcResponses, funcSCS, funcSysReq = 0, 1, 2, 3, 4

	dt3270, dtSCS, dtResponse, dtBind, dtUnbind, dtNVT, dtSSCP, dtPrintEOJ = 0, 1, 2, 3, 4, 5, 7, 8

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
	if s.printer != nil && s.printer.cfg.Associate {
		return false
	}
	return s.sentTType && s.us[optBinary] && s.them[optBinary] && s.us[optEOR] && s.them[optEOR]
}

// read is the reader goroutine.
func (s *Session) read() error {
	var rec []byte
	data := func(b byte) error {
		if !s.in3270() {
			if s.us[optTN3270E] || s.startTLS && !s.secure {
				return nil
			}
			if s.printer != nil {
				return ErrNotSupported
			}
			s.mu.Lock()
			if s.transfer != nil {
				s.transfer.finish(errors.New("kalium3270: transfer interrupted by NVT mode"))
				s.transfer = nil
			}
			if !s.screen.nvt {
				s.keys, s.keyBytes = nil, 0
			}
			s.implicit()
			s.screen.writeNVT([]byte{b})
			s.mu.Unlock()
			s.changed()
			s.markReady()
			return nil
		}
		if s.startTLS && !s.secure {
			// Required STARTTLS is pending: discard host records until the
			// upgrade completes, so no printer job or 3270 record is processed
			// on an unencrypted connection.
			rec = rec[:0]
			return nil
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
			s.markReady()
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
	s.trace("option", opt, cmd, 0)
	switch cmd {
	case tnDO:
		switch opt {
		case optStartTLS:
			if !s.startTLS || s.secure {
				return s.raw(tnIAC, tnWONT, opt)
			}
			if s.us[opt] {
				return nil
			}
			s.us[opt] = true
			return s.raw(tnIAC, tnWILL, opt, tnIAC, tnSB, opt, 1, tnIAC, tnSE)
		case optBinary, optTType, optEOR, optTN3270E, optSGA:
			if opt == optTN3270E && s.disableTN3270E {
				return s.raw(tnIAC, tnWONT, opt)
			}
			if s.us[opt] {
				return nil
			}
			s.setUs(opt, true)
			return s.raw(tnIAC, tnWILL, opt)
		}
		return s.raw(tnIAC, tnWONT, opt)
	case tnDONT:
		if opt == optStartTLS && s.startTLS && !s.secure {
			return errors.New("kalium3270: host refused required STARTTLS")
		}
		if s.us[opt] {
			s.setUs(opt, false)
			return s.raw(tnIAC, tnWONT, opt)
		}
	case tnWILL:
		if opt == optBinary || opt == optEOR || opt == optEcho || opt == optSGA {
			if s.them[opt] {
				return nil
			}
			s.them[opt] = true
			if opt == optEcho {
				s.mu.Lock()
				s.remoteEcho = true
				s.mu.Unlock()
			}
			return s.raw(tnIAC, tnDO, opt)
		}
		return s.raw(tnIAC, tnDONT, opt)
	case tnWONT:
		if s.them[opt] {
			s.them[opt] = false
			if opt == optEcho {
				s.mu.Lock()
				s.remoteEcho = false
				s.mu.Unlock()
			}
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
			s.bindInfo = BindInfo{}
			s.responses, s.sysReq, s.functionsDone = false, false, false
			s.luIndex = 0
			if len(s.luNames) > 0 {
				s.requestedLU = s.luNames[0]
			}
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
	if len(b) > 0 && b[0] == optStartTLS {
		if len(b) != 2 || b[1] != 1 || !s.startTLS || !s.us[optStartTLS] || s.secure {
			return errors.New("kalium3270: unexpected STARTTLS subnegotiation")
		}
		return s.upgradeTLS()
	}
	if len(b) >= 2 && b[0] == optTType && b[1] == ttypeSEND && s.us[optTType] {
		if s.sentTType && len(s.luNames) > 1 {
			s.luIndex = (s.luIndex + 1) % len(s.luNames)
			s.requestedLU = s.luNames[s.luIndex]
		}
		name := s.deviceType(false)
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
		return s.requestDevice()
	case b[1] == eDeviceType && b[2] == eIS:
		if _, lu, ok := bytes.Cut(b[3:], []byte{eConnect}); ok {
			s.mu.Lock()
			s.lu = printable(lu)
			s.mu.Unlock()
		}
		return s.sendSub([]byte{optTN3270E, eFunctions, eRequest}, s.supportedFunctions())
	case b[1] == eDeviceType && b[2] == eReject:
		reason := -1
		if len(b) >= 5 && b[3] == eReason {
			reason = int(b[4])
		}
		if (reason == 0 || reason == 1 || reason == 3) && s.luIndex+1 < len(s.luNames) {
			s.luIndex++
			s.requestedLU = s.luNames[s.luIndex]
			return s.requestDevice()
		}
		return fmt.Errorf("kalium3270: host rejected the device type or LU name (RFC 2355 reason %d)", reason)
	case b[1] == eFunctions && (b[2] == eIS || b[2] == eRequest):
		var agreed []byte
		for _, f := range s.supportedFunctions() {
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
		if s.printer != nil {
			s.printer.scsEnabled = slices.Contains(agreed, funcSCS)
			s.printer.dsEnabled = slices.Contains(agreed, funcDataStream)
			if !s.printer.scsEnabled && !s.printer.dsEnabled {
				return errors.New("kalium3270: host negotiated no printer data stream")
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
	if s.startTLS && !s.secure {
		// Required STARTTLS is pending: reject the record so no printer job
		// or 3270 record is processed before the connection is encrypted.
		return nil
	}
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
	var command byte
	if dataType == dt3270 && len(rec) > 0 {
		switch rec[0] {
		case cmdW, cmdEW, cmdEWA, cmdWSF, cmdEAU, cmdRB, cmdRM, cmdRMA:
			command = rec[0]
		}
	}
	s.trace("record", dataType, command, 0)
	var reply []byte
	var err error
	s.wmu.Lock()
	defer s.changed()
	defer s.wmu.Unlock()
	if s.printer != nil {
		return s.printRecord(dataType, rspFlag, seq, rec, e)
	}
	s.mu.Lock()
	responses := s.responses
	transfer := s.transfer
	switch dataType {
	case dt3270:
		s.mu.Unlock()
		reply, err = s.process3270(rec)
		s.mu.Lock()
	case dtBind:
		if s.transfer != nil {
			s.transfer.finish(errors.New("kalium3270: transfer interrupted by BIND"))
			s.transfer = nil
		}
		s.keys, s.keyBytes = nil, 0
		err = s.acceptBind(rec)
	case dtNVT:
		if s.transfer != nil {
			s.transfer.finish(errors.New("kalium3270: transfer interrupted by NVT mode"))
			s.transfer = nil
		}
		s.keys, s.keyBytes = nil, 0
		s.implicit()
		s.screen.writeNVT(rec)
	case dtSSCP:
		if !s.screen.sscp {
			if s.transfer != nil {
				s.transfer.finish(errors.New("kalium3270: transfer interrupted by SSCP-LU mode"))
				s.transfer = nil
			}
			s.keys, s.keyBytes = nil, 0
		}
		s.implicit()
		s.screen.writeSSCP(rec)
	case dtUnbind:
		if s.transfer != nil {
			s.transfer.finish(errors.New("kalium3270: transfer interrupted by UNBIND"))
			s.transfer = nil
		}
		s.keys, s.keyBytes = nil, 0
		s.implicit()
		s.bindInfo = BindInfo{}
		s.screen.defaultRows, s.screen.defaultCols = 24, 80
		s.screen.altRows, s.screen.altCols = s.screen.maxRows, s.screen.maxCols
		s.screen.erase(false)
		s.screen.lock = LockSystem
	}
	if dataType == dt3270 && err == nil {
		s.responseTime()
	} else if dataType != dt3270 {
		s.sentAt = time.Time{}
		s.lastResponse = 0
	}
	s.mu.Unlock()

	if err != nil && transfer != nil {
		transfer.completing = false
		reply = transfer.fail(err, transfer.lastRequest)
	}
	// A bad record gets a negative response, not a disconnect.
	if responses && (dataType == dt3270 || dataType == dtBind) && (rspFlag == rspAlways || rspFlag == rspErrorOnly && err != nil) {
		flag := byte(rspPositive)
		if err != nil {
			flag = rspNegative
		}
		// Data byte 0 is DEVICE-END when positive, COMMAND-REJECT when negative.
		if err := s.sendLocked([]byte{dtResponse, 0, flag, byte(seq >> 8), byte(seq)}, []byte{0}); err != nil {
			return err
		}
	}
	if reply != nil {
		if err := s.sendLocked([]byte{dt3270, 0, 0}, reply); err != nil {
			if transfer != nil {
				transfer.finishReply(err)
			}
			return err
		}
	}
	if err == nil {
		if transfer != nil {
			transfer.finishReply(nil)
		}
		return s.drainKeys()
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
	return s.sendLocked(header, payload)
}

// sendLocked requires wmu, keeping host responses ahead of keyboard input.
func (s *Session) sendLocked(header, payload []byte) error {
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

// markReady never exposes an unencrypted session when STARTTLS was requested.
func (s *Session) markReady() {
	if !s.startTLS || s.secure {
		s.readyOnce.Do(func() { close(s.ready) })
	}
}

// bufferedConn preserves TLS bytes read ahead by the Telnet reader.
type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c bufferedConn) Read(p []byte) (int, error) { return c.r.Read(p) }

func (s *Session) upgradeTLS() error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	t := tls.Client(bufferedConn{s.conn, s.br}, s.tlsConfig)
	if err := t.HandshakeContext(s.tlsContext); err != nil {
		return err
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	s.conn = t
	s.tn3270e, s.responses, s.sysReq, s.remoteEcho = false, false, false, false
	s.mu.Unlock()
	s.br = bufio.NewReader(t)
	s.us, s.them = [256]bool{}, [256]bool{}
	s.sentTType, s.functionsDone, s.secure = false, false, true
	s.luIndex = 0
	if len(s.luNames) > 0 {
		s.requestedLU = s.luNames[0]
	}
	return nil
}

func (s *Session) deviceType(extended bool) string {
	if s.terminalType != "" {
		return s.terminalType
	}
	if s.printer != nil {
		return "IBM-3287-1"
	}
	if extended {
		return fmt.Sprintf("IBM-3278-%d-E", s.model)
	}
	return fmt.Sprintf("IBM-3279-%d-E", s.model)
}

func (s *Session) requestDevice() error {
	parts := [][]byte{{optTN3270E, eDeviceType, eRequest}, []byte(s.deviceType(true))}
	if s.requestedLU != "" {
		assoc := byte(eConnect)
		if s.printer != nil && s.printer.cfg.Associate {
			assoc = 0
		}
		parts = append(parts, []byte{assoc}, []byte(s.requestedLU))
	}
	return s.sendSub(parts...)
}

func (s *Session) supportedFunctions() []byte {
	if s.printer != nil {
		return []byte{funcBindImage, funcDataStream, funcResponses, funcSCS}
	}
	return functions
}
