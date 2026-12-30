package kalium3270

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/encoding/charmap"
)

func negotiateClassic(h *host) {
	h.send(tnIAC, tnDO, optTType)
	h.expect(tnIAC, tnWILL, optTType)
	h.send(sub(optTType, ttypeSEND))
	h.expect(sub(optTType, ttypeIS, ascii("IBM-3279-2-E")))
	h.send(tnIAC, tnDO, optEOR, tnIAC, tnWILL, optEOR, tnIAC, tnDO, optBinary, tnIAC, tnWILL, optBinary)
	h.expect(tnIAC, tnWILL, optEOR, tnIAC, tnDO, optEOR, tnIAC, tnWILL, optBinary, tnIAC, tnDO, optBinary)
}

func TestOversizeAndBind(t *testing.T) {
	s := newScreen(5, charmap.CodePage037)
	s.maxRows, s.maxCols, s.altRows, s.altCols = 60, 160, 60, 160
	s.erase(true)
	if s.rows != 60 || s.cols != 160 {
		t.Fatal("oversize", s.rows, s.cols)
	}
	bind := make([]byte, 25)
	bind[0], bind[20], bind[21], bind[22], bind[23], bind[24] = 0x31, 32, 80, 50, 132, 0x7f
	if err := s.bind(bind); err != nil {
		t.Fatal(err)
	}
	if s.rows != 32 || s.cols != 80 || s.lock != LockSystem {
		t.Fatal("BIND default")
	}
	s.apply([]byte{cmdEWA, 2})
	if s.rows != 50 || s.cols != 132 {
		t.Fatal("BIND alternate")
	}
	bind[22] = 255
	if err := s.bind(bind); !errors.Is(err, errData) || s.rows != 50 {
		t.Fatal("invalid BIND changed screen", err)
	}
	for _, data := range [][]byte{nil, {0x31}, make([]byte, 25)} {
		if !errors.Is(s.bind(data), errData) {
			t.Fatalf("accepted BIND %x", data)
		}
	}
	for _, cfg := range []Config{{Rows: 60}, {Rows: 23, Cols: 80}, {Rows: 256, Cols: 256}, {Rows: 24, Cols: int(^uint(0) >> 1)}} {
		if _, err := Dial(context.Background(), cfg); err == nil {
			t.Fatalf("accepted dimensions %+v", cfg)
		}
	}
}

func TestNVTDisplay(t *testing.T) {
	s := newScreen(2, charmap.CodePage037)
	for _, b := range []byte("Login: é\r\n\x1b[2;4Habc\x1b[1D!\x1b]title\a\x1bPignored\x1b\\") {
		s.writeNVT([]byte{b})
	}
	if !s.nvt || s.lock != Unlocked || !strings.HasPrefix(row0(s), "Login: é") {
		t.Fatal("NVT text", row0(s))
	}
	if got := string([]rune(s.snapshot().Text())[81+3 : 81+6]); got != "ab!" {
		t.Fatalf("ANSI cursor %q", got)
	}
	s.writeNVT([]byte("\x1b[24;1Hbottom\r\n"))
	if s.snapshot().At(22, 0).Rune != 'b' {
		t.Fatal("scroll")
	}
	s.writeNVT([]byte("\x1b[2J\x1b[H"))
	if strings.TrimSpace(s.snapshot().Text()) != "" || s.cursor != 0 {
		t.Fatal("erase/home")
	}
	s.apply(cat(cmdEW, 2, "HOST"))
	if s.nvt || !strings.HasPrefix(row0(s), "HOST") {
		t.Fatal("NVT to 3270")
	}
}

func TestNVTFallback(t *testing.T) {
	conn, done := pipe(t, func(h *host) {
		h.send(tnIAC, tnWILL, optEcho)
		h.expect(tnIAC, tnDO, optEcho)
		h.send(ascii("Login: "))
		h.expect(ascii("user\r\n"))
		negotiateClassic(h)
		h.send(form(), eor)
		io.Copy(io.Discard, h.r)
	})
	s, err := Dial(context.Background(), Config{Conn: conn})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	waitFor(t, s, func(sc Screen) bool { return strings.HasPrefix(sc.Text(), "Login: ") })
	if err := errors.Join(s.Type("user"), s.Enter()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, s, func(sc Screen) bool { return sc.Formatted && !sc.NVT })
	s.Close()
	<-done
}

func TestStartTLS(t *testing.T) {
	server := httptest.NewTLSServer(nil)
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	for _, trusted := range []bool{true, false} {
		t.Run(map[bool]string{true: "trusted", false: "untrusted"}[trusted], func(t *testing.T) {
			conn, done := pipe(t, func(h *host) {
				h.send(tnIAC, tnDO, optStartTLS)
				h.expect(tnIAC, tnWILL, optStartTLS, sub(optStartTLS, 1))
				h.send(sub(optStartTLS, 1))
				c := tls.Server(h.c, server.TLS)
				if err := c.Handshake(); err != nil {
					if trusted {
						t.Error(err)
					}
					return
				}
				h.c, h.r = c, bufio.NewReader(c)
				negotiateClassic(h)
				h.send(form(), eor)
				io.Copy(io.Discard, h.r)
			})
			cfg := &tls.Config{ServerName: "example.com"}
			if trusted {
				cfg.RootCAs = roots
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			s, err := Dial(ctx, Config{Conn: conn, TLS: cfg, StartTLS: true})
			if trusted {
				if err != nil {
					t.Fatal(err)
				}
				waitFor(t, s, func(sc Screen) bool { return sc.Formatted })
				s.Close()
			} else {
				var cert *tls.CertificateVerificationError
				if !errors.As(err, &cert) {
					t.Fatal("certificate not verified", err)
				}
			}
			<-done
		})
	}
}

func TestStartTLSRequired(t *testing.T) {
	conn, done := pipe(t, func(h *host) {
		h.send(tnIAC, tnDONT, optStartTLS)
	})
	if _, err := Dial(context.Background(), Config{Conn: conn, StartTLS: true}); err == nil || !strings.Contains(err.Error(), "required STARTTLS") {
		t.Fatal(err)
	}
	<-done
}

// TestStartTLSPrinterBeforeUpgrade verifies that no printer job is written to
// the spool before required STARTTLS completes. The host negotiates TN3270E
// (making in3270() true), sends a printer record, then refuses STARTTLS.
// Dial must fail and the output writer must receive nothing.
func TestStartTLSPrinterBeforeUpgrade(t *testing.T) {
	var out bytes.Buffer
	conn, done := pipe(t, func(h *host) {
		// TN3270E printer negotiation (no Associate): in3270() becomes true
		// once functionsDone is set.
		h.send(tnIAC, tnDO, optTN3270E)
		h.expect(tnIAC, tnWILL, optTN3270E)
		h.send(sub(optTN3270E, eSend, eDeviceType))
		h.expect(sub(optTN3270E, eDeviceType, eRequest, ascii("IBM-3287-1")))
		h.send(sub(optTN3270E, eDeviceType, eIS, ascii("IBM-3287-1"), eConnect, ascii("PRINT01")))
		h.expect(sub(optTN3270E, eFunctions, eRequest, []byte{0, 1, 2, 3}))
		h.send(sub(optTN3270E, eFunctions, eIS, []byte{0, 1, 2, 3}))
		// in3270() is now true; host sends a printer record before STARTTLS.
		h.send(dtSCS, 0, rspAlways, 0, 1, "PRINT", 0x15, eor)
		// Refuse STARTTLS.
		h.send(tnIAC, tnDONT, optStartTLS)
		io.Copy(io.Discard, h.r)
	})
	cfg := Config{Conn: conn, StartTLS: true, Printer: &PrinterConfig{Output: &out}}
	if _, err := Dial(context.Background(), cfg); err == nil || !strings.Contains(err.Error(), "required STARTTLS") {
		t.Fatalf("expected STARTTLS refusal, got %v", err)
	}
	if out.String() != "" {
		t.Fatalf("printer wrote before STARTTLS completed: %q", out.String())
	}
	<-done
}

func TestStartTLSNoDowngrade(t *testing.T) {
	conn, done := pipe(t, func(h *host) {
		negotiateClassic(h)
		h.send(form(), eor)
		io.Copy(io.Discard, h.r)
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if s, err := Dial(ctx, Config{Conn: conn, StartTLS: true}); s != nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("unencrypted session exposed", s, err)
	}
	<-done
}

func TestNVTRecord(t *testing.T) {
	s := &Session{screen: newScreen(2, charmap.CodePage037), updates: make(chan struct{}, 1)}
	s.us[optTN3270E] = true
	if err := s.record(cat(dtNVT, 0, 0, 0, 0, ascii("NVT"))); err != nil || !s.screen.nvt {
		t.Fatal(err)
	}
	if !bytes.HasPrefix([]byte(s.Snapshot().Text()), []byte("NVT")) {
		t.Fatal("NVT record")
	}
}
