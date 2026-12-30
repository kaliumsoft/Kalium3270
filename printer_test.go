package kalium3270

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"

	"golang.org/x/text/encoding/charmap"
)

func TestSCSPrint(t *testing.T) {
	for _, chunk := range []int{1, 2, 100} {
		var out bytes.Buffer
		jobs := 0
		p := newPrinter(PrinterConfig{Output: &out, EndJob: func() error { jobs++; return nil }}, charmap.CodePage037)
		data := cat("HELLO", 0x15, "AB", 0x16, "C", 0x15, 0x2b, 0xc1, 5, 20, 1, 20, 9, "X", 0x05, "Y", 0x15, 0x35, 3, []byte{0x1b, 'E', '!'}, "Z")
		for i := 0; i < len(data); i += chunk {
			if err := p.scs(data[i:min(len(data), i+chunk)]); err != nil {
				t.Fatal(chunk, err)
			}
		}
		if err := p.endJob(); err != nil {
			t.Fatal(err)
		}
		if out.String() != "HELLO\nAC\nX       Y\n\x1bE!Z\n" {
			t.Fatalf("chunks %d: %q", chunk, out.String())
		}
		if jobs != 1 || p.jobs.Load() != 1 || p.bytes.Load() != int64(out.Len()) {
			t.Fatal("job accounting", jobs)
		}
	}
}

func TestPrinterFormattedAndUnformatted(t *testing.T) {
	var out bytes.Buffer
	p := newPrinter(PrinterConfig{Output: &out}, charmap.CodePage037)
	if _, err := p.ds(cat(cmdW, 8, "HELLO", 0x15, "WORLD", 0x19)); err != nil {
		t.Fatal(err)
	}
	if out.String() != "HELLO\nWORLD\n" || p.jobs.Load() != 1 {
		t.Fatalf("unformatted %q", out.String())
	}
	out.Reset()
	if _, err := p.ds(cat(cmdEW, 0x18, orderSF, 0x4c, "SECRET", sba(10), orderSF, 0x40, "VISIBLE")); err != nil {
		t.Fatal(err)
	}
	if err := p.endJob(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "SECRET") || !strings.Contains(out.String(), "VISIBLE") {
		t.Fatalf("hidden field printed: %q", out.String())
	}
}

func TestPrinterFailures(t *testing.T) {
	p := newPrinter(PrinterConfig{Output: shortTransferWriter{}}, charmap.CodePage037)
	if err := p.scs(cat("DATA", 0x15)); !errors.Is(err, io.ErrShortWrite) {
		t.Fatal("short printer write", err)
	}
	p = newPrinter(PrinterConfig{Output: io.Discard}, charmap.CodePage037)
	if err := p.scs([]byte{0x35, 4, 1}); err != nil {
		t.Fatal(err)
	}
	if err := p.endJob(); !errors.Is(err, errData) {
		t.Fatal("incomplete printer control", err)
	}
	if _, err := p.ds([]byte{cmdW, 8, orderRA}); !errors.Is(err, errData) {
		t.Fatal("truncated RA", err)
	}
}

func negotiatePrinter(h *host, associate bool) {
	h.send(tnIAC, tnDO, optTN3270E)
	h.expect(tnIAC, tnWILL, optTN3270E)
	h.send(sub(optTN3270E, eSend, eDeviceType))
	if associate {
		h.expect(sub(optTN3270E, eDeviceType, eRequest, ascii("IBM-3287-1"), 0, ascii("TERM01")))
	} else {
		h.expect(sub(optTN3270E, eDeviceType, eRequest, ascii("IBM-3287-1")))
	}
	h.send(sub(optTN3270E, eDeviceType, eIS, ascii("IBM-3287-1"), eConnect, ascii("PRINT01")))
	h.expect(sub(optTN3270E, eFunctions, eRequest, []byte{0, 1, 2, 3}))
	h.send(sub(optTN3270E, eFunctions, eIS, []byte{0, 1, 2, 3}))
}

func TestTN3270EPrinter(t *testing.T) {
	var out bytes.Buffer
	flushed := bufio.NewWriter(&out)
	conn, done := pipe(t, func(h *host) {
		negotiatePrinter(h, true)
		h.send(dtSCS, 0, rspAlways, 0, 1, "PRINT", 0x15, eor)
		h.expect(dtResponse, 0, rspPositive, 0, 1, 0, eor)
		h.send(dtPrintEOJ, 0, rspAlways, 0, 2, eor)
		h.expect(dtResponse, 0, rspPositive, 0, 2, 0, eor)
		io.Copy(io.Discard, h.r)
	})
	s, err := Dial(context.Background(), Config{Conn: conn, LUName: "TERM01", Printer: &PrinterConfig{Output: flushed, Associate: true}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for s.PrinterStatus().Jobs != 1 {
		select {
		case <-s.Updates():
		case <-s.Done():
			t.Fatal(s.Err())
		}
	}
	if out.String() != "PRINT\n" || s.LUName() != "PRINT01" {
		t.Fatal(out.String(), s.LUName())
	}
	s.Close()
	<-done
}

func TestPrinterNegativeResponse(t *testing.T) {
	conn, done := pipe(t, func(h *host) {
		negotiatePrinter(h, false)
		h.send(dtSCS, 0, rspAlways, 0, 1, "PRINT", 0x15, eor)
		h.expect(dtResponse, 0, rspNegative, 0, 1, 1, eor)
	})
	s, err := Dial(context.Background(), Config{Conn: conn, Printer: &PrinterConfig{Output: shortTransferWriter{}}})
	if err != nil {
		t.Fatal(err)
	}
	<-s.Done()
	<-done
	if !errors.Is(s.Err(), io.ErrShortWrite) {
		t.Fatal(s.Err())
	}
	if !errors.Is(s.Err(), ErrPrinterOutput) {
		t.Fatal("lost printer output error classification", s.Err())
	}
}

func TestClassicPrinter(t *testing.T) {
	var out bytes.Buffer
	conn, done := pipe(t, func(h *host) {
		h.send(tnIAC, tnDO, optTType)
		h.expect(tnIAC, tnWILL, optTType)
		h.send(sub(optTType, ttypeSEND))
		h.expect(sub(optTType, ttypeIS, ascii("IBM-3287-1")))
		h.send(tnIAC, tnDO, optEOR, tnIAC, tnWILL, optEOR, tnIAC, tnDO, optBinary, tnIAC, tnWILL, optBinary)
		h.expect(tnIAC, tnWILL, optEOR, tnIAC, tnDO, optEOR, tnIAC, tnWILL, optBinary, tnIAC, tnDO, optBinary)
		h.send(cmdW, 8, "CLASSIC", 0x19, eor)
		h.expect([]byte{1, 0x6c, 0xd9, 2, 0}, eor)
		io.Copy(io.Discard, h.r)
	})
	s, err := Dial(context.Background(), Config{Conn: conn, Printer: &PrinterConfig{Output: &out}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for s.PrinterStatus().Jobs != 1 {
		select {
		case <-s.Updates():
		case <-s.Done():
			t.Fatal(s.Err())
		}
	}
	if out.String() != "CLASSIC\n" {
		t.Fatalf("classic print %q", out.String())
	}
	s.Close()
	<-done
}

func TestPrinterDisconnectRetainsPartial(t *testing.T) {
	var out bytes.Buffer
	conn, done := pipe(t, func(h *host) {
		negotiatePrinter(h, false)
		h.send(dtSCS, 0, rspAlways, 0, 1, "PARTIAL", eor)
		h.expect(dtResponse, 0, rspPositive, 0, 1, 0, eor)
		h.c.Close()
	})
	s, err := Dial(context.Background(), Config{Conn: conn, Printer: &PrinterConfig{Output: bufio.NewWriter(&out)}})
	if err != nil {
		t.Fatal(err)
	}
	<-s.Done()
	<-done
	if !errors.Is(s.Err(), io.ErrUnexpectedEOF) || out.String() != "PARTIAL" || s.PrinterStatus().Jobs != 0 {
		t.Fatal("partial print lost", s.Err(), out.String())
	}
}

// TestPrinterResetRetainsPartial covers a TCP reset (a transport failure,
// not io.EOF): the reset must still flush acknowledged partial output.
func TestPrinterResetRetainsPartial(t *testing.T) {
	var out bytes.Buffer
	conn, done := pipe(t, func(h *host) {
		negotiatePrinter(h, false)
		h.send(dtSCS, 0, rspAlways, 0, 1, "PARTIAL", eor)
		h.expect(dtResponse, 0, rspPositive, 0, 1, 0, eor)
		// Abortive close: send a TCP reset instead of a clean FIN.
		if tc, ok := h.c.(*net.TCPConn); ok {
			tc.SetLinger(0)
		}
		h.c.Close()
	})
	s, err := Dial(context.Background(), Config{Conn: conn, Printer: &PrinterConfig{Output: &out}})
	if err != nil {
		t.Fatal(err)
	}
	<-s.Done()
	<-done
	if !errors.Is(s.Err(), io.ErrUnexpectedEOF) || out.String() != "PARTIAL" || s.PrinterStatus().Jobs != 0 {
		t.Fatal("partial print lost on reset", s.Err(), out.String())
	}
}
