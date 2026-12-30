package kalium3270

import (
	"errors"
	"fmt"
	"strings"

	"golang.org/x/text/encoding/charmap"
)

func cutNumber(b byte) (int, bool) {
	r := charmap.CodePage037.DecodeByte(b)
	i := strings.IndexRune(cutNumbers, r)
	return i, i >= 0
}

func cutEncodedNumber(n int) byte {
	b, _ := charmap.CodePage037.EncodeRune(rune(cutNumbers[n&63]))
	return b
}

func cutAck() []byte { return appendAddress([]byte{aidEnter}, 0) }

func cutAbort(seq byte) []byte {
	out := appendAddress([]byte{pfAIDs[1]}, 0)
	out = appendAddress(append(out, orderSBA), 1915)
	return append(out, 0xc3, seq, 0x81, 0x94)
}

func (t *Transfer) cutDecode(data []byte) ([]byte, error) {
	var out []byte
	for _, b := range data {
		selector := -1
		for i, s := range cutSelectors {
			if b == s {
				selector = i
				break
			}
		}
		if selector >= 0 {
			t.quadrant = selector
			continue
		}
		if t.quadrant < 0 {
			return nil, errData
		}
		i := strings.IndexRune(cutAlphabet, charmap.CodePage037.DecodeByte(b))
		if i < 0 {
			return nil, errData
		}
		v := cutValues[t.quadrant][i]
		if v == 0 && (t.quadrant != 2 || b != 0xc1) {
			return nil, errData
		}
		out = append(out, v)
	}
	return out, nil
}

func (t *Transfer) cutEncode(b byte) ([]byte, error) {
	if b == 0 {
		out := []byte{0xc1}
		if t.quadrant != 2 {
			out = append([]byte{cutSelectors[2]}, out...)
			t.quadrant = 2
		}
		return out, nil
	}
	for attempt := -1; attempt < len(cutValues); attempt++ {
		q := attempt
		if attempt == -1 {
			q = t.quadrant
		}
		if q < 0 {
			continue
		}
		for i, v := range cutValues[q] {
			if v != b {
				continue
			}
			c, _ := charmap.CodePage037.EncodeRune(rune(cutAlphabet[i]))
			out := []byte{c}
			if t.quadrant != q {
				out = append([]byte{cutSelectors[q]}, out...)
				t.quadrant = q
			}
			return out, nil
		}
	}
	return nil, errData
}

func (t *Transfer) cut(raw []byte) []byte {
	if len(raw) != 1920 {
		return t.fail(errData, 0)
	}
	if err := t.startProtocol("CUT"); err != nil {
		return t.fail(err, 0)
	}
	t.cutSeq = raw[1]
	t.mu.Lock()
	aborting := t.aborting
	t.mu.Unlock()
	if (aborting || t.ctx.Err() != nil) && raw[0] != 0xc3 {
		return t.fail(t.abortError(), 0)
	}
	switch raw[0] {
	case 0xc3: // Control frame.
		switch uint16(raw[2])<<8 | uint16(raw[3]) {
		case 0x8181:
			t.opened, t.quadrant, t.cutHaveSeq = true, -1, false
		case 0x8189:
			if err := t.flushDestination(); err != nil {
				return t.fail(err, 0)
			}
			t.completing, t.completionErr = true, nil
		case 0x8194, 0x8198:
			var msg strings.Builder
			for _, b := range raw[4:84] {
				msg.WriteRune(t.s.screen.cp.DecodeByte(b))
			}
			t.completing, t.completionErr = true, fmt.Errorf("kalium3270: IND$FILE: %q", strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(msg.String()), "$")))
		default:
			return t.fail(errData, 0)
		}
		t.changed()
		return cutAck()
	case 0xc1: // Download data.
		if !t.opened || t.cfg.Destination == nil {
			return t.fail(errData, 0)
		}
		hi, ok1 := cutNumber(raw[3])
		lo, ok2 := cutNumber(raw[4])
		seq, ok3 := cutNumber(raw[1])
		checksum, ok4 := cutNumber(raw[2])
		n := hi*64 + lo
		if !ok1 || !ok2 || !ok3 || !ok4 || n < 0 || n > 1909 {
			return t.fail(errData, 0)
		}
		var sum byte
		for _, b := range raw[5 : 5+n] {
			sum ^= b
		}
		if int(sum&63) != checksum {
			return appendAddress([]byte{pfAIDs[0]}, 0)
		}
		if t.cutHaveSeq && t.record == uint32(seq) {
			return cutAck()
		}
		if t.cutHaveSeq && uint32(seq) != (t.record+1)&63 {
			return appendAddress([]byte{pfAIDs[0]}, 0)
		}
		data := raw[5 : 5+n]
		if !(n == 2 && data[0] == 0x5c && data[1] == 0xa9) {
			decoded, err := t.cutDecode(data)
			if err != nil {
				return t.fail(err, 0)
			}
			if err := t.writeData(decoded); err != nil {
				return t.fail(err, 0)
			}
		}
		t.cutHaveSeq, t.record = true, uint32(seq)
		t.changed()
		return cutAck()
	case 0xc2: // Upload request; field starts at offset 2.
		if !t.opened || t.source == nil {
			return t.fail(errData, 0)
		}
		t.cutSeq = raw[3]
		if _, ok := cutNumber(t.cutSeq); !ok {
			return t.fail(errData, 0)
		}
		var data []byte
		// At most two encoded bytes per input byte; leave room for a selector.
		for len(data) < 1910 && (!t.eof || len(t.pending) != 0) {
			b, err := t.readData(1)
			if err != nil {
				return t.fail(err, 0)
			}
			if len(b) == 0 {
				break
			}
			encoded, err := t.cutEncode(b[0])
			if err != nil {
				return t.fail(err, 0)
			}
			data = append(data, encoded...)
		}
		if len(data) == 0 {
			data = []byte{0x5c, 0xa9}
		}
		var sum byte
		for _, b := range data {
			sum ^= b
		}
		out := appendAddress([]byte{aidEnter}, 0)
		out = appendAddress(append(out, orderSBA), 2)
		out = append(out, raw[2], raw[3], cutEncodedNumber(int(sum)), cutEncodedNumber(len(data)>>6), cutEncodedNumber(len(data)))
		out = append(out, data...)
		t.lastReply = out
		t.changed()
		return out
	case 0x4c:
		if t.cfg.Source == nil || t.lastReply == nil {
			return t.fail(errors.New("kalium3270: CUT retransmit without pending data"), 0)
		}
		return t.lastReply
	default:
		return t.fail(errData, 0)
	}
}
