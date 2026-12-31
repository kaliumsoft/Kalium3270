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

// CUT quadrant selectors and byte mappings; alphabet indices travel as CP037.
var cutSelectors = [...]byte{0x5e, 0x7e, 0x5c, 0x7d}
var cutValues = [4][77]byte{
	{
		0x40, 0xc1, 0xc2, 0xc3, 0xc4, 0xc5, 0xc6, 0xc7, 0xc8, 0xc9, 0xd1, 0xd2, 0xd3,
		0xd4, 0xd5, 0xd6, 0xd7, 0xd8, 0xd9, 0xe2, 0xe3, 0xe4, 0xe5, 0xe6, 0xe7, 0xe8,
		0xe9, 0x81, 0x82, 0x83, 0x84, 0x85, 0x86, 0x87, 0x88, 0x89, 0x91, 0x92, 0x93,
		0x94, 0x95, 0x96, 0x97, 0x98, 0x99, 0xa2, 0xa3, 0xa4, 0xa5, 0xa6, 0xa7, 0xa8,
		0xa9, 0xf0, 0xf1, 0xf2, 0xf3, 0xf4, 0xf5, 0xf6, 0xf7, 0xf8, 0xf9, 0x6c, 0x50,
		0x6d, 0x4d, 0x5d, 0x4c, 0x4e, 0x6b, 0x60, 0x4b, 0x61, 0x7a, 0x6e, 0x6f,
	},
	{
		0x20, 0x41, 0x42, 0x43, 0x44, 0x45, 0x46, 0x47, 0x48, 0x49, 0x4a, 0x4b, 0x4c,
		0x4d, 0x4e, 0x4f, 0x50, 0x51, 0x52, 0x53, 0x54, 0x55, 0x56, 0x57, 0x58, 0x59,
		0x5a, 0x61, 0x62, 0x63, 0x64, 0x65, 0x66, 0x67, 0x68, 0x69, 0x6a, 0x6b, 0x6c,
		0x6d, 0x6e, 0x6f, 0x70, 0x71, 0x72, 0x73, 0x74, 0x75, 0x76, 0x77, 0x78, 0x79,
		0x7a, 0x30, 0x31, 0x32, 0x33, 0x34, 0x35, 0x36, 0x37, 0x38, 0x39, 0x25, 0x26,
		0x27, 0x28, 0x29, 0x2a, 0x2b, 0x2c, 0x2d, 0x2e, 0x2f, 0x3a, 0x3b, 0x3f,
	},
	{
		0x00, 0x00, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b,
		0x0c, 0x0d, 0x0e, 0x0f, 0x10, 0x11, 0x12, 0x13, 0x14, 0x15, 0x16, 0x17, 0x18,
		0x19, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x00, 0x3c, 0x3d, 0x3e, 0x00, 0xfa, 0xfb, 0xfc, 0xfd, 0xfe, 0xff, 0x7b, 0x7c,
		0x7d, 0x7e, 0x7f, 0x1a, 0x1b, 0x1c, 0x1d, 0x1e, 0x1f, 0x00, 0x00, 0x00,
	},
	{
		0x00, 0xa0, 0xa1, 0xea, 0xeb, 0xec, 0xed, 0xee, 0xef, 0xe0, 0xe1, 0xaa, 0xab,
		0xac, 0xad, 0xae, 0xaf, 0xb0, 0xb1, 0xb2, 0xb3, 0xb4, 0xb5, 0xb6, 0xb7, 0xb8,
		0xb9, 0x80, 0x00, 0xca, 0xcb, 0xcc, 0xcd, 0xce, 0xcf, 0xc0, 0x00, 0x8a, 0x8b,
		0x8c, 0x8d, 0x8e, 0x8f, 0x90, 0x00, 0xda, 0xdb, 0xdc, 0xdd, 0xde, 0xdf, 0xd0,
		0x00, 0x00, 0x21, 0x22, 0x23, 0x24, 0x5b, 0x5c, 0x00, 0x5e, 0x5f, 0x00, 0x9c,
		0x9d, 0x9e, 0x9f, 0xba, 0xbb, 0xbc, 0xbd, 0xbe, 0xbf, 0x9a, 0x9b, 0x00,
	},
}

const cutAlphabet = " ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789%&_()<+,-./:>?"
const cutNumbers = "abcdefghijklmnopqrstuvwxyz&-.,:+ABCDEFGHIJKLMNOPQRSTUVWXYZ012345"
