package kalium3270

import (
	"io"
	"testing"

	"golang.org/x/text/encoding/charmap"
)

func FuzzPrinter(f *testing.F) {
	f.Add(cat("hello", 0x15, 0x2b, 0xc1, 4, 80, 1, 80), cat(cmdW, 8, "page", 0x19))
	f.Add([]byte{0x35, 255}, []byte{cmdW, 8, orderRA, 0x3f, 0xff, 0xc1})
	f.Fuzz(func(t *testing.T, a, b []byte) {
		if len(a) > maxRecord || len(b) > maxRecord {
			t.Skip()
		}
		p := newPrinter(PrinterConfig{Output: io.Discard}, charmap.CodePage037)
		p.scs(a)
		p.scs(b)
		p.endJob()
		p = newPrinter(PrinterConfig{Output: io.Discard}, charmap.CodePage037)
		p.ds(a)
		p.ds(b)
		p.endJob()
	})
}

func FuzzTransfer(f *testing.F) {
	f.Add(dftOpen("FT:DATA"), dftInsert([]byte("data")))
	f.Add([]byte{0, 5, 0xd0, 0x46, 0x11}, cutDownload(0, []byte{0x5c, 0xc1}))
	f.Fuzz(func(t *testing.T, a, b []byte) {
		if len(a) > transferBuffer || len(b) > transferBuffer {
			t.Skip()
		}
		x := testTransfer(t, TransferConfig{Destination: io.Discard})
		x.dft(a)
		x.dft(b)
		x = testTransfer(t, TransferConfig{Destination: io.Discard})
		x.cut(a)
		x.cut(b)
	})
}
