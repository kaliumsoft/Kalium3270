package kalium3270

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func testTransfer(t *testing.T, cfg TransferConfig) *Transfer {
	s := &Session{screen: newTest(t, cat(cmdEW, 2)), updates: make(chan struct{}, 1)}
	x := &Transfer{s: s, cfg: cfg, ctx: context.Background(), done: make(chan struct{}), updates: make(chan struct{}, 1), quadrant: -1}
	if cfg.Source != nil {
		x.source = bufio.NewReader(cfg.Source)
	}
	s.transfer = x
	return x
}

func dftOpen(name string) []byte {
	f := make([]byte, 35)
	f[1], f[2], f[4] = 35, 0xd0, 0x12
	copy(f[28:], []byte(name+strings.Repeat(" ", 7-len(name))))
	return f
}

func dftInsert(data []byte) []byte {
	f := []byte{0, 0, 0xd0, 0x47, 4, 0xc0, 0x80, 0x61, 0, 0}
	binary.BigEndian.PutUint16(f, uint16(10+len(data)))
	binary.BigEndian.PutUint16(f[8:], uint16(5+len(data)))
	return append(f, data...)
}

func TestDFTDownload(t *testing.T) {
	var output bytes.Buffer
	x := testTransfer(t, TransferConfig{Destination: &output})
	if got := x.dft(dftOpen("FT:DATA")); !bytes.Equal(got, []byte{0x88, 0, 5, 0xd0, 0, 9}) {
		t.Fatalf("open %x", got)
	}
	data := []byte{0, 1, 0x7f, 0x80, 0xff}
	if got := x.dft(dftInsert(data)); !bytes.Equal(got, []byte{0x88, 0, 11, 0xd0, 0x47, 5, 0x63, 6, 0, 0, 0, 1}) {
		t.Fatalf("data ack %x", got)
	}
	if !bytes.Equal(output.Bytes(), data) || x.Bytes() != 5 {
		t.Fatal("download bytes", output.Bytes(), x.Bytes())
	}
	x.dft(dftOpen("FT:MSG"))
	x.dft(dftInsert([]byte("TRANS03 Complete$")))
	x.finishReply(nil)
	if err := x.Wait(); err != nil || x.s.transfer != nil {
		t.Fatal(err)
	}
	got, err := x.s.process3270([]byte{cmdWSF, 0, 5, 0xd0, 0x41, 0x12})
	if err != nil || !bytes.Equal(got, []byte{0x88, 0, 5, 0xd0, 0x41, 9}) {
		t.Fatalf("message close %x %v", got, err)
	}
}

func TestDFTUpload(t *testing.T) {
	data := make([]byte, 256)
	for i := range data {
		data[i] = byte(i)
	}
	x := testTransfer(t, TransferConfig{Source: bytes.NewReader(data)})
	x.dft(dftOpen("FT:DATA"))
	got := x.dft([]byte{0, 5, 0xd0, 0x46, 0x11})
	wantHeader := []byte{0x88, 1, 0x10, 0xd0, 0x46, 5, 0x63, 6, 0, 0, 0, 1, 0xc0, 0x80, 0x61, 1, 5}
	if len(got) != 273 || !bytes.Equal(got[:17], wantHeader) || !bytes.Equal(got[17:], data) {
		t.Fatalf("upload %x", got)
	}
	retry, err := x.s.process3270([]byte{cmdRM})
	if err != nil || !bytes.Equal(retry, got) || x.Bytes() != 256 {
		t.Fatal("replay changed data", err, x.Bytes())
	}
	if eof := x.dft([]byte{0, 5, 0xd0, 0x46, 0x11}); !bytes.Equal(eof, []byte{0x88, 0, 9, 0xd0, 0x46, 8, 0x69, 4, 0x22, 0}) {
		t.Fatalf("EOF %x", eof)
	}
}

func TestTransferText(t *testing.T) {
	x := testTransfer(t, TransferConfig{Source: strings.NewReader("Héllo\nnext\r\n"), Text: true})
	data, err := x.readData(4096)
	if err != nil || !bytes.Equal(data, []byte{'H', 0xa9, 'l', 'l', 'o', '\r', '\n', 'n', 'e', 'x', 't', '\r', '\n'}) {
		t.Fatalf("text upload %x %v", data, err)
	}
	var output bytes.Buffer
	x = testTransfer(t, TransferConfig{Destination: &output, Text: true})
	if err := x.writeData(data); err != nil || output.String() != "Héllo\nnext\n" {
		t.Fatalf("text download %q %v", output.String(), err)
	}
}

func TestCUTBinaryRoundTrip(t *testing.T) {
	x := testTransfer(t, TransferConfig{})
	var wire []byte
	for i := 0; i < 256; i++ {
		b, err := x.cutEncode(byte(i))
		if err != nil {
			t.Fatal(i, err)
		}
		wire = append(wire, b...)
	}
	if !bytes.HasPrefix(wire, []byte{0x5c, 0xc1, 0xc2}) {
		t.Fatalf("NULL mapping %x", wire[:3])
	}
	x.quadrant = -1
	data, err := x.cutDecode(wire)
	if err != nil || len(data) != 256 {
		t.Fatal("CUT decode", err, len(data))
	}
	for i, b := range data {
		if b != byte(i) {
			t.Fatalf("byte %d = %x", i, b)
		}
	}
}

func cutControl(status uint16) []byte {
	raw := make([]byte, 1920)
	raw[0], raw[2], raw[3] = 0xc3, byte(status>>8), byte(status)
	return raw
}

func cutDownload(seq int, data []byte) []byte {
	raw := make([]byte, 1920)
	raw[0], raw[1] = 0xc1, cutEncodedNumber(seq)
	var sum byte
	for _, b := range data {
		sum ^= b
	}
	raw[2], raw[3], raw[4] = cutEncodedNumber(int(sum)), cutEncodedNumber(len(data)>>6), cutEncodedNumber(len(data))
	copy(raw[5:], data)
	return raw
}

func TestCUTDownload(t *testing.T) {
	var output bytes.Buffer
	x := testTransfer(t, TransferConfig{Destination: &output})
	x.cut(cutControl(0x8181))
	frame := cutDownload(0, []byte{0x5c, 0xc1, 0xc2}) // binary 00 01
	x.cut(frame)
	x.cut(frame)
	if !bytes.Equal(output.Bytes(), []byte{0, 1}) {
		t.Fatalf("duplicate frame wrote twice: %x", output.Bytes())
	}
	bad := cutDownload(1, []byte{0xc3})
	bad[2] ^= 1
	if got := x.cut(bad); len(got) != 3 || got[0] != pfAIDs[0] || output.Len() != 2 {
		t.Fatalf("bad checksum %x", got)
	}
	x.cut(cutDownload(1, []byte{0x5c, 0xa9}))
	x.cut(cutControl(0x8189))
	x.finishReply(nil)
	if err := x.Wait(); err != nil {
		t.Fatal(err)
	}
}

type shortTransferWriter struct{}

func (shortTransferWriter) Write(b []byte) (int, error) { return max(0, len(b)-1), nil }

func TestTransferErrors(t *testing.T) {
	x := testTransfer(t, TransferConfig{Destination: shortTransferWriter{}})
	x.dft(dftOpen("FT:DATA"))
	x.dft(dftInsert([]byte("data")))
	if !errors.Is(x.Wait(), io.ErrShortWrite) {
		t.Fatal(x.Err())
	}
	for _, field := range [][]byte{nil, {0, 5, 0xd0, 0, 0x12}, {0, 10, 0xd0, 0x47, 4, 0xc0, 0x80, 0x61, 0, 4}} {
		x := testTransfer(t, TransferConfig{Destination: io.Discard})
		x.dft(field)
		if x.Err() == nil {
			t.Fatalf("accepted malformed %x", field)
		}
	}
	for _, file := range []string{"", "FILE\nLOGOFF", "FILE;LOGOFF", "FILE\x1b"} {
		if _, err := (TransferConfig{HostFile: file, Destination: io.Discard}).command(); err == nil {
			t.Fatalf("accepted host name %q", file)
		}
	}
}

func hostRecord(h *host, record []byte) {
	h.send(bytes.ReplaceAll(record, []byte{tnIAC}, []byte{tnIAC, tnIAC}), eor)
}

func TestTransferWire(t *testing.T) {
	command := "IND$FILE GET 'USER.DATA'"
	data := []byte{0, 1, 0xff, 'a'}
	conn, done := pipe(t, func(h *host) {
		negotiateClassic(h)
		h.send(cmdEW, 2, orderSF, 0x40, "old input", sba(60), orderSF, 0x60, sba(20), orderIC, eor)
		h.expect(aidEnter, appendAddress(nil, 1+len(command)), sba(1), command, eor)
		hostRecord(h, append([]byte{cmdWSF}, dftOpen("FT:DATA")...))
		h.expect([]byte{0x88, 0, 5, 0xd0, 0, 9}, eor)
		hostRecord(h, append([]byte{cmdWSF}, dftInsert(data)...))
		h.expect([]byte{0x88, 0, 11, 0xd0, 0x47, 5, 0x63, 6, 0, 0, 0, 1}, eor)
		hostRecord(h, append([]byte{cmdWSF}, dftOpen("FT:MSG")...))
		h.expect([]byte{0x88, 0, 5, 0xd0, 0, 9}, eor)
		hostRecord(h, append([]byte{cmdWSF}, dftInsert([]byte("TRANS03 Complete$"))...))
		h.expect([]byte{0x88, 0, 11, 0xd0, 0x47, 5, 0x63, 6, 0, 0, 0, 1}, eor)
		io.Copy(io.Discard, h.r)
	})
	s, err := Dial(context.Background(), Config{Conn: conn})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	waitFor(t, s, func(sc Screen) bool { return sc.Lock == Unlocked })
	var output bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	x, err := s.StartTransfer(ctx, TransferConfig{HostFile: "'USER.DATA'", Destination: &output})
	if err != nil {
		t.Fatal(err)
	}
	if err := x.Wait(); err != nil || !bytes.Equal(output.Bytes(), data) {
		t.Fatal(err, output.Bytes())
	}
	s.Close()
	<-done
}

func TestTransferPreflight(t *testing.T) {
	s := &Session{screen: newTest(t, form()), updates: make(chan struct{}, 1)}
	s.screen.typeText("keep")
	before := s.Snapshot().Text()
	if _, err := s.StartTransfer(context.Background(), TransferConfig{HostFile: "USER.DATA", Destination: io.Discard}); !errors.Is(err, ErrOverflow) || s.Snapshot().Text() != before {
		t.Fatal("preflight changed input", err)
	}
}

func TestTransferCancelWire(t *testing.T) {
	conn, done := pipe(t, func(h *host) {
		negotiateClassic(h)
		h.send(cmdEW, 2, eor)
		command := "IND$FILE GET USER.DATA"
		h.expect(aidEnter, appendAddress(nil, len(command)), command, eor)
		hostRecord(h, append([]byte{cmdWSF}, dftOpen("FT:DATA")...))
		h.expect([]byte{0x88, 0, 5, 0xd0, 0, 9}, eor)
		h.expect([]byte{0x88, 0, 9, 0xd0, 0, 8, 0x69, 4, 1, 0}, eor)
		h.send(cmdEW, 2, eor)
		io.Copy(io.Discard, h.r)
	})
	s, err := Dial(context.Background(), Config{Conn: conn})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	waitFor(t, s, func(sc Screen) bool { return sc.Lock == Unlocked })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	x, err := s.StartTransfer(ctx, TransferConfig{HostFile: "USER.DATA", Destination: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	for x.Protocol() != "DFT" {
		select {
		case <-x.Updates():
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if err := s.Enter(); !errors.Is(err, ErrTransferActive) {
		t.Fatal("input not reserved", err)
	}
	x.Cancel()
	if err := x.Wait(); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	waitFor(t, s, func(sc Screen) bool { return !sc.Transfer && sc.Lock == Unlocked })
	s.Close()
	<-done
}

func TestCUTUpload(t *testing.T) {
	x := testTransfer(t, TransferConfig{Source: bytes.NewReader([]byte{0, 1, 0xff})})
	x.cut(cutControl(0x8181))
	raw := make([]byte, 1920)
	raw[0], raw[2], raw[3] = 0xc2, 0xc1, cutEncodedNumber(0)
	out := x.cut(raw)
	if len(out) < 11 || out[0] != aidEnter || out[3] != orderSBA || decodeAddress(out[4], out[5]) != 2 {
		t.Fatalf("CUT upload %x", out)
	}
	decoder := testTransfer(t, TransferConfig{})
	data, err := decoder.cutDecode(out[11:])
	if err != nil || !bytes.Equal(data, []byte{0, 1, 0xff}) {
		t.Fatalf("CUT upload bytes %x %v", data, err)
	}
	raw[0] = 0x4c
	if got := x.cut(raw); !bytes.Equal(got, out) || x.Bytes() != 3 {
		t.Fatal("CUT replay reread source")
	}
	raw[0], raw[3] = 0xc2, cutEncodedNumber(1)
	if got := x.cut(raw); !bytes.Equal(got[len(got)-2:], []byte{0x5c, 0xa9}) {
		t.Fatalf("CUT EOF %x", got)
	}
}

func TestTransferEnvelopePreflight(t *testing.T) {
	x := testTransfer(t, TransferConfig{Source: strings.NewReader("unconsumed")})
	x.dft(dftOpen("FT:DATA"))
	req := []byte{0, 5, 0xd0, 0x46, 0x11}
	for _, data := range [][]byte{append(append([]byte{cmdWSF}, req...), req...), append(append([]byte{cmdWSF}, req...), 0)} {
		if _, err := x.s.process3270(data); !errors.Is(err, errData) || x.Bytes() != 0 {
			t.Fatal("consumed source before validation", err, x.Bytes())
		}
	}
}

func TestCUTWire(t *testing.T) {
	frame := func(raw []byte) []byte { return append(append([]byte{cmdEW, 2}, raw[:1919]...), orderSF, 0x70) }
	conn, done := pipe(t, func(h *host) {
		negotiateClassic(h)
		h.send(cmdEW, 2, eor)
		command := "IND$FILE GET USER.DATA"
		h.expect(aidEnter, appendAddress(nil, len(command)), command, eor)
		hostRecord(h, frame(cutControl(0x8181)))
		h.expect(aidEnter, appendAddress(nil, 0), eor)
		hostRecord(h, frame(cutDownload(0, []byte{0x5c, 0xc1, 0xc2})))
		h.expect(aidEnter, appendAddress(nil, 0), eor)
		hostRecord(h, frame(cutControl(0x8189)))
		h.expect(aidEnter, appendAddress(nil, 0), eor)
		io.Copy(io.Discard, h.r)
	})
	s, err := Dial(context.Background(), Config{Conn: conn})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	waitFor(t, s, func(sc Screen) bool { return sc.Lock == Unlocked })
	var output bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	x, err := s.StartTransfer(ctx, TransferConfig{HostFile: "USER.DATA", Destination: bufio.NewWriter(&output)})
	if err != nil {
		t.Fatal(err)
	}
	if err := x.Wait(); err != nil || !bytes.Equal(output.Bytes(), []byte{0, 1}) {
		t.Fatal(err, output.Bytes())
	}
	if s.Snapshot().Lock != LockSystem {
		t.Fatal("CUT completed before host restored prompt")
	}
	s.Close()
	<-done
}

// TK5 sends Set Cursor or Insert, which ask for nothing, in the same record
// as the Get or Data Insert.
func TestDFTNoReplyFieldSharesRecord(t *testing.T) {
	x := testTransfer(t, TransferConfig{Source: strings.NewReader("data")})
	x.dft(dftOpen("FT:DATA"))
	for _, first := range []byte{0x45, 0x47} {
		rec := []byte{cmdWSF, 0, 6, 0xd0, first, 0x11, 0, 0, 5, 0xd0, 0x46, 0x11}
		if got, err := x.s.process3270(rec); err != nil || len(got) == 0 {
			t.Fatalf("D0%02x11 with Get: %x %v", first, got, err)
		}
	}
}

// truncatedSource supplies its data and then reports truncation, simulating
// a source that cannot deliver the full requested block.
type truncatedSource struct {
	data []byte
	pos  int
}

func (s *truncatedSource) Read(p []byte) (int, error) {
	if s.pos >= len(s.data) {
		return 0, io.ErrUnexpectedEOF
	}
	n := copy(p, s.data[s.pos:])
	s.pos += n
	return n, nil
}

func TestReadDataBinaryTruncated(t *testing.T) {
	src := &truncatedSource{data: []byte{1, 2, 3, 4, 5, 6, 7, 8, 9}}
	x := testTransfer(t, TransferConfig{Source: src})
	data, err := x.readData(4096)
	if err == nil {
		t.Fatal("expected truncation error, got nil")
	}
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("expected io.ErrUnexpectedEOF, got %v", err)
	}
	if !bytes.Equal(data, []byte{1, 2, 3, 4, 5, 6, 7, 8, 9}) {
		t.Fatalf("expected partial data, got %x", data)
	}
	if !x.eof {
		t.Error("eof not set")
	}
}

func TestDFTUploadTruncatedSource(t *testing.T) {
	data := []byte{1, 2, 3, 4, 5}
	x := testTransfer(t, TransferConfig{Source: &truncatedSource{data: data}})
	x.dft(dftOpen("FT:DATA"))
	x.dft([]byte{0, 5, 0xd0, 0x46, 0x11})
	if !errors.Is(x.Err(), io.ErrUnexpectedEOF) {
		t.Fatalf("expected truncation error to fail transfer, got %v", x.Err())
	}
}

func TestReadDataBinaryCleanShortRead(t *testing.T) {
	// A clean source that ends after fewer bytes than requested must succeed.
	src := bytes.NewReader([]byte{1, 2, 3})
	x := testTransfer(t, TransferConfig{Source: src})
	data, err := x.readData(4096)
	if err != nil {
		t.Fatalf("expected success for clean short read, got %v", err)
	}
	if !bytes.Equal(data, []byte{1, 2, 3}) {
		t.Fatalf("expected all data, got %x", data)
	}
	if !x.eof {
		t.Error("eof not set")
	}
}

// failWriteConn is a net.Conn whose writes always fail, used to prove that a
// failed StartTransfer leaves the screen untouched.
type failWriteConn struct{ net.Conn }

func (failWriteConn) Write([]byte) (int, error)        { return 0, errors.New("conn write failed") }
func (failWriteConn) SetWriteDeadline(time.Time) error { return nil }

func TestStartTransferSendFailureKeepsScreen(t *testing.T) {
	s := &Session{
		screen:  newTest(t, cat(cmdEW, 2, orderSF, 0x40, sba(4), "KEEP", sba(10), orderSF, 0x60)),
		updates: make(chan struct{}, 1),
		conn:    failWriteConn{},
	}
	s.screen.lock = Unlocked
	before := s.Snapshot().Text()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := s.StartTransfer(ctx, TransferConfig{HostFile: "'USER.DATA'", Destination: io.Discard}); err == nil {
		t.Fatal("expected send failure")
	}
	if s.transfer != nil {
		t.Fatal("transfer not cleared on failure")
	}
	if got := s.Snapshot().Text(); got != before {
		t.Fatalf("screen changed on failed transfer: %q, want %q", got, before)
	}
}

// dummyConn accepts writes without failing, used to drive StartTransfer to
// completion in tests.
type dummyConn struct{ net.Conn }

func (dummyConn) Write(b []byte) (int, error) { return len(b), nil }
func (dummyConn) SetWriteDeadline(time.Time) error {
	return nil
}

func TestStartTransferUnformattedStartsAtZero(t *testing.T) {
	sc := newTest(t, cat(cmdEW, 0x02)) // unformatted screen
	sc.lock = Unlocked
	// Stale input before the cursor on an unformatted screen.
	sc.cursor = 0
	if err := sc.typeText("OLD"); err != nil {
		t.Fatal(err)
	}
	sc.cursor = 5
	s := &Session{
		screen:  sc,
		updates: make(chan struct{}, 1),
		conn:    dummyConn{},
	}
	before := s.Snapshot().Text()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	x, err := s.StartTransfer(ctx, TransferConfig{HostFile: "USER.DATA", Destination: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	defer x.Cancel()
	got := s.Snapshot().Text()
	if !strings.HasPrefix(got, "IND$FILE GET USER.DATA") {
		t.Fatalf("transfer command not written from address zero on unformatted screen: %q (before %q)", got, before)
	}
	if strings.Contains(got, "OLD") {
		t.Fatalf("stale input not cleared on unformatted screen: %q", got)
	}
}
