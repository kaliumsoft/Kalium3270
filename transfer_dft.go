package kalium3270

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
)

const transferBuffer = 4096

func dftReply(request uint16, body []byte) []byte {
	out := []byte{aidSF}
	out = binary.BigEndian.AppendUint16(out, uint16(5+len(body)))
	out = append(out, 0xd0, byte(request>>8), byte(request))
	return append(out, body...)
}

func dftError(request, reason uint16) []byte {
	return dftReply(request&0xff00|8, []byte{0x69, 4, byte(reason >> 8), byte(reason)})
}

func (t *Transfer) dft(field []byte) []byte {
	if len(field) < 5 {
		return t.fail(errData, 0x0012)
	}
	request := binary.BigEndian.Uint16(field[3:5])
	t.lastRequest = request
	if err := t.startProtocol("DFT"); err != nil {
		return t.fail(err, request)
	}
	t.mu.Lock()
	aborting := t.aborting
	t.mu.Unlock()
	if (aborting || t.ctx.Err() != nil) && !t.message && request != 0x0012 && request != 0x4112 {
		return t.fail(t.abortError(), request)
	}
	switch request {
	case 0x0012: // Open: short (35 bytes) or long (41 bytes).
		pos := 28
		if len(field) == 41 {
			pos = 34
		} else if len(field) != 35 {
			return t.fail(errData, request)
		}
		name := strings.TrimRight(string(field[pos:pos+7]), " ")
		t.message = name == "FT:MSG"
		if !t.message {
			if t.opened {
				return t.fail(errors.New("kalium3270: unexpected second file channel"), request)
			}
			t.opened = true
		}
		t.record = 1
		t.changed()
		return dftReply(9, nil)
	case 0x4711, 0x4511: // Insert and Set Cursor require no reply.
		if !t.opened && !t.message {
			return t.fail(errData, request)
		}
		return nil
	case 0x4704: // Data Insert.
		if len(field) < 10 || field[5] != 0xc0 || field[6] != 0x80 || field[7] != 0x61 {
			return t.fail(errData, request)
		}
		n := int(binary.BigEndian.Uint16(field[8:10])) - 5
		if n < 0 || len(field) > transferBuffer || n != len(field)-10 || !t.opened && !t.message {
			return t.fail(errData, request)
		}
		data := field[10:]
		if t.message {
			message, _, _ := strings.Cut(string(data), "$")
			if strings.HasPrefix(message, "TRANS03") {
				if flushErr := t.flushDestination(); flushErr != nil {
					return t.fail(flushErr, request)
				}
				t.completing, t.completionErr = true, nil
			} else {
				t.completing, t.completionErr = true, fmt.Errorf("kalium3270: IND$FILE: %q", message)
			}
		} else if err := t.writeData(data); err != nil {
			return t.fail(err, request)
		}
		body := binary.BigEndian.AppendUint32([]byte{0x63, 6}, t.record)
		t.record++
		t.changed()
		return dftReply(0x4705, body)
	case 0x4611: // Get: upload data or EOF, cached for Read Modified retransmission.
		if !t.opened || t.message {
			return t.fail(errData, request)
		}
		data, err := t.readData(transferBuffer - 27)
		if err != nil {
			return t.fail(err, request)
		}
		var out []byte
		if len(data) == 0 {
			out = dftError(request, 0x2200)
		} else {
			body := binary.BigEndian.AppendUint32([]byte{0x63, 6}, t.record)
			t.record++
			body = append(body, 0xc0, 0x80, 0x61)
			body = binary.BigEndian.AppendUint16(body, uint16(len(data)+5))
			out = dftReply(0x4605, append(body, data...))
		}
		t.lastReply = out
		t.changed()
		return out
	case 0x4112: // Close: completion is reported separately on FT:MSG.
		return dftReply(0x4109, nil)
	default:
		return t.fail(fmt.Errorf("kalium3270: unsupported DFT request %04x", request), request)
	}
}

func (t *Transfer) abortError() error {
	if err := t.Err(); err != nil {
		return err
	}
	if err := t.ctx.Err(); err != nil {
		return err
	}
	return errors.New("kalium3270: transfer aborted")
}
