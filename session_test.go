package kalium3270

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type host struct {
	t *testing.T
	c net.Conn
	r *bufio.Reader
}

func (h *host) send(parts ...any) {
	if _, err := h.c.Write(cat(parts...)); err != nil {
		h.t.Error(err)
	}
}

// expect reads exactly the given bytes from the client.
func (h *host) expect(parts ...any) {
	want := cat(parts...)
	got := make([]byte, len(want))
	if _, err := io.ReadFull(h.r, got); err != nil || !bytes.Equal(got, want) {
		h.t.Errorf("host got %x (%v), want %x", got, err, want)
		h.c.Close()
	}
}

// pipe returns a loopback connection and runs script as the host on the other end.
func pipe(t *testing.T, script func(*host)) (net.Conn, <-chan struct{}) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	done := make(chan struct{})
	go func() {
		defer close(done)
		c, err := l.Accept()
		if err != nil {
			return
		}
		t.Cleanup(func() { c.Close() })
		c.SetDeadline(time.Now().Add(5 * time.Second))
		script(&host{t, c, bufio.NewReader(c)})
	}()
	c, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return c, done
}

func waitFor(t *testing.T, s *Session, ok func(Screen) bool) {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for !ok(s.Snapshot()) {
		select {
		case <-s.Updates():
		case <-timeout:
			t.Fatalf("timeout; screen:\n%s", s.Snapshot().Text())
		}
	}
}

func sub(parts ...any) []byte { return cat(tnIAC, tnSB, cat(parts...), tnIAC, tnSE) }

var eor = []byte{tnIAC, tnEOR}

func ascii(s string) []byte { return []byte(s) }

func TestTN3270E(t *testing.T) {
	conn, hostDone := pipe(t, func(h *host) {
		h.send(tnIAC, tnDO, optTN3270E)
		h.expect(tnIAC, tnWILL, optTN3270E)
		h.send(sub(optTN3270E, eSend, eDeviceType))
		h.expect(sub(optTN3270E, eDeviceType, eRequest, ascii("IBM-3278-2-E"), eConnect, ascii("LU01")))
		h.send(sub(optTN3270E, eDeviceType, eIS, ascii("IBM-3278-2-E"), eConnect, ascii("LU01")))
		h.expect(sub(optTN3270E, eFunctions, eRequest, functions))
		h.send(sub(optTN3270E, eFunctions, eIS, functions))

		// SSCP-LU logon screen.
		h.send(dtSSCP, 0, 0, 0, 0, "LOGON", 0x15, eor)
		h.expect(dtSSCP, 0, 0, 0, 0, "tso", eor)

		h.send(dt3270, 0, rspAlways, 0, 7, form(), eor)
		h.expect(dtResponse, 0, rspPositive, 0, 7, 0, eor)
		h.expect(dt3270, 0, 0, 0, 1, aidEnter, appendAddress(nil, 13), sba(11), "me", eor)

		h.expect(tnIAC, tnIP, tnIAC, tnAO)
		h.send(dt3270, 0, rspErrorOnly, 0, 8, 0x99, eor)
		h.expect(dtResponse, 0, rspNegative, 0, 8, 0, eor)

		// IAC doubling both ways: in the sequence number and in an SA value.
		h.send(dt3270, 0, 0, tnIAC, tnIAC, 9, cmdEW, 2, orderSA, xaForeground, tnIAC, tnIAC, "A", eor)
		h.send(dt3270, 0, rspAlways, 0, 10, cmdRB, eor)
		h.expect(dtResponse, 0, rspPositive, 0, 10, 0, eor)
		h.r.ReadSlice(tnEOR)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := Dial(ctx, Config{Conn: conn, LUName: "LU01"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if !s.TN3270E() || s.LUName() != "LU01" {
		t.Error("negotiation:", s.TN3270E(), s.LUName())
	}
	waitFor(t, s, func(sn Screen) bool { return strings.HasPrefix(sn.Text(), "LOGON") && sn.Lock == Unlocked })
	if err := s.Type("tso"); err != nil {
		t.Fatal(err)
	}
	if err := s.Enter(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, s, func(sn Screen) bool { return sn.Formatted && sn.Lock == Unlocked })
	if err := s.Type("me"); err != nil {
		t.Fatal(err)
	}
	if err := s.Enter(); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(s.Attn(), s.SysReq()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, s, func(sn Screen) bool { return strings.HasPrefix(sn.Text(), "A") })
	<-hostDone
	s.Close()
	<-s.Done()
	if !errors.Is(s.Err(), ErrClosed) || !errors.Is(s.Enter(), ErrClosed) {
		t.Error("after close:", s.Err())
	}
}

func classic(t *testing.T) func(*host) {
	return func(h *host) {
		h.send(tnIAC, tnDO, optTType)
		h.expect(tnIAC, tnWILL, optTType)
		h.send(sub(optTType, ttypeSEND))
		h.expect(sub(optTType, ttypeIS, ascii("IBM-3279-4-E")))
		h.send(tnIAC, tnDO, optEOR, tnIAC, tnWILL, optEOR, tnIAC, tnDO, optBinary, tnIAC, tnWILL, optBinary)
		h.expect(tnIAC, tnWILL, optEOR, tnIAC, tnDO, optEOR, tnIAC, tnWILL, optBinary, tnIAC, tnDO, optBinary)
		h.send(cmdEWA, 2, "HELLO", eor)
		h.expect(tnIAC, tnBRK)
		h.expect(0xf3, 0x40, 0x40, "HELLO", eor) // PF3, unformatted
		h.c.Close()
	}
}

func TestClassic(t *testing.T) {
	conn, hostDone := pipe(t, classic(t))
	s, err := Dial(context.Background(), Config{Conn: conn, Model: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	waitFor(t, s, func(sn Screen) bool { return sn.Rows == 43 && sn.Lock == Unlocked })
	if s.TN3270E() || !errors.Is(s.SysReq(), ErrNotSupported) {
		t.Error("classic session claims TN3270E")
	}
	if err := errors.Join(s.Attn(), s.PF(3)); err != nil {
		t.Fatal(err)
	}
	<-hostDone
	<-s.Done()
	if !errors.Is(s.Err(), io.EOF) {
		t.Error("Err:", s.Err())
	}
}

func TestDialFailures(t *testing.T) {
	conn, _ := pipe(t, func(h *host) {
		h.send(tnIAC, tnDO, optTN3270E, sub(optTN3270E, eDeviceType, eReject, eReason, 3))
		io.Copy(io.Discard, h.r)
	})
	if _, err := Dial(context.Background(), Config{Conn: conn}); err == nil || !strings.Contains(err.Error(), "reason 3") {
		t.Error("reject:", err)
	}

	conn, _ = pipe(t, func(h *host) { io.Copy(io.Discard, h.r) })
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := Dial(ctx, Config{Conn: conn}); !errors.Is(err, context.DeadlineExceeded) {
		t.Error("cancel:", err)
	}

	conn, _ = pipe(t, func(h *host) {
		h.send(tnIAC, tnSB, make([]byte, maxSub+1))
		io.Copy(io.Discard, h.r)
	})
	if _, err := Dial(context.Background(), Config{Conn: conn}); !errors.Is(err, errTooLong) {
		t.Error("oversize:", err)
	}

	for _, cfg := range []Config{{Model: 9}, {LUName: "A\xffB"}} {
		if _, err := Dial(context.Background(), cfg); err == nil {
			t.Error("accepted", cfg)
		}
	}
}

func TestTLSVerifies(t *testing.T) {
	srv := httptest.NewTLSServer(nil)
	defer srv.Close()
	_, err := Dial(context.Background(), Config{Address: srv.Listener.Addr().String(), TLS: &tls.Config{}})
	var cert *tls.CertificateVerificationError
	if !errors.As(err, &cert) {
		t.Error("untrusted certificate:", err)
	}
}
