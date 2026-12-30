package kalium3270

import (
	"context"
	"io"
	"strings"
	"testing"
)

func TestLUFallback(t *testing.T) {
	conn, done := pipe(t, func(h *host) {
		h.send(tnIAC, tnDO, optTN3270E)
		h.expect(tnIAC, tnWILL, optTN3270E)
		h.send(sub(optTN3270E, eSend, eDeviceType))
		h.expect(sub(optTN3270E, eDeviceType, eRequest, ascii("IBM-3278-2-E"), eConnect, ascii("BUSY")))
		h.send(sub(optTN3270E, eDeviceType, eReject, eReason, 1))
		h.expect(sub(optTN3270E, eDeviceType, eRequest, ascii("IBM-3278-2-E"), eConnect, ascii("FREE")))
		h.send(sub(optTN3270E, eDeviceType, eIS, ascii("IBM-3278-2-E"), eConnect, ascii("FREE")))
		h.expect(sub(optTN3270E, eFunctions, eRequest, functions))
		h.send(sub(optTN3270E, eFunctions, eIS, functions))
		io.Copy(io.Discard, h.r)
	})
	s, err := Dial(context.Background(), Config{Conn: conn, LUNames: []string{"BUSY", "FREE"}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.LUName() != "FREE" {
		t.Fatal(s.LUName())
	}
	s.Close()
	<-done
}

func TestClassicControls(t *testing.T) {
	conn, done := pipe(t, func(h *host) {
		h.send(tnIAC, tnDO, optTN3270E)
		h.expect(tnIAC, tnWONT, optTN3270E)
		h.send(tnIAC, tnDO, optTType)
		h.expect(tnIAC, tnWILL, optTType)
		for _, lu := range []string{"ONE", "TWO", "ONE"} {
			h.send(sub(optTType, ttypeSEND))
			h.expect(sub(optTType, ttypeIS, ascii("IBM-DYNAMIC@"+lu)))
		}
		h.send(tnIAC, tnDO, optEOR, tnIAC, tnWILL, optEOR, tnIAC, tnDO, optBinary, tnIAC, tnWILL, optBinary)
		h.expect(tnIAC, tnWILL, optEOR, tnIAC, tnDO, optEOR, tnIAC, tnWILL, optBinary, tnIAC, tnDO, optBinary)
		io.Copy(io.Discard, h.r)
	})
	s, err := Dial(context.Background(), Config{Conn: conn, DisableTN3270E: true, TerminalType: "IBM-DYNAMIC", LUNames: []string{"ONE", "TWO"}})
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	<-done
}

func TestNegotiationValidation(t *testing.T) {
	for _, cfg := range []Config{{LUName: "X", LUNames: []string{"Y"}}, {LUNames: []string{"BAD@LU"}}, {TerminalType: "IBM\r\n"}, {TerminalType: strings.Repeat("X", 41)}} {
		if _, err := Dial(context.Background(), cfg); err == nil {
			t.Fatal("invalid negotiation config", cfg)
		}
	}
}
