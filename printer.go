package kalium3270

import (
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
)

// ErrPrinterOutput distinguishes a failed sink/callback from a normal host EOF.
var ErrPrinterOutput = errors.New("kalium3270: printer output failed")

// PrinterConfig configures a 3287 printer connection. Output receives print
// data; the caller owns the writer. Associate requests the printer belonging
// to Config.LUName and requires TN3270E.
type PrinterConfig struct {
	Output    io.Writer
	Associate bool
	// EndJob runs after all bytes of a complete job have been written and flushed.
	// Callbacks and writes must return promptly and must not call Session methods.
	EndJob func() error
}

type printerState struct {
	cfg                             PrinterConfig
	scsEnabled, dsEnabled           bool
	cp                              *charmap.Charmap
	jobs                            atomic.Uint64
	bytes                           atomic.Int64
	active                          bool
	failure                         error
	line                            [256]rune
	raw                             [256][]byte
	rawBytes                        int
	pos, row                        int
	width, left, right, top, bottom int
	htabs, vtabs                    [256]bool
	pending                         []byte
	charset                         byte
	page                            []cell
	address, used, dsWidth          int
}

// PrinterStatus reports completed jobs and bytes successfully written to Output.
type PrinterStatus struct {
	Jobs  uint64
	Bytes int64
}

func (s *Session) PrinterStatus() PrinterStatus {
	if s.printer == nil {
		return PrinterStatus{}
	}
	return PrinterStatus{Jobs: s.printer.jobs.Load(), Bytes: s.printer.bytes.Load()}
}

func newPrinter(cfg PrinterConfig, cp *charmap.Charmap) *printerState {
	return &printerState{cfg: cfg, cp: cp, width: 132, right: 132}
}

func (p *printerState) write(b []byte) error {
	n, err := p.cfg.Output.Write(b)
	p.bytes.Add(int64(n))
	if err == nil && n != len(b) {
		err = io.ErrShortWrite
	}
	return err
}

func (p *printerState) flushLine(newline, reset bool) error {
	last := 0
	for i, r := range p.line {
		if r != 0 && r != ' ' {
			last = i + 1
		}
	}
	for i, r := range p.raw {
		if len(r) != 0 && i > last {
			last = i
		}
	}
	var out []byte
	for i := 0; i <= last; i++ {
		out = append(out, p.raw[i]...)
		if i < last {
			r := p.line[i]
			if r == 0 {
				r = ' '
			}
			out = utf8.AppendRune(out, r)
		}
	}
	if newline {
		out = append(out, '\n')
	}
	if len(out) > 0 {
		if err := p.write(out); err != nil {
			return err
		}
	}
	clear(p.line[:])
	clear(p.raw[:])
	p.rawBytes = 0
	if reset {
		p.pos = p.left
	}
	if newline {
		p.row++
	}
	return nil
}

func (p *printerState) formfeed() error {
	if err := p.flushLine(false, true); err != nil {
		return err
	}
	if err := p.write([]byte{'\f'}); err != nil {
		return err
	}
	p.row = 0
	if p.top > 0 {
		if err := p.write([]byte(strings.Repeat("\n", p.top))); err != nil {
			return err
		}
		p.row = p.top
	}
	return nil
}

func (p *printerState) put(r rune) error {
	if p.bottom > 0 && p.row >= p.bottom {
		if err := p.formfeed(); err != nil {
			return err
		}
	}
	if p.pos >= p.right {
		if err := p.flushLine(true, true); err != nil {
			return err
		}
	}
	if p.bottom > 0 && p.row >= p.bottom {
		if err := p.formfeed(); err != nil {
			return err
		}
	}
	if p.pos < 0 || p.pos >= len(p.line) {
		return errData
	}
	p.line[p.pos] = r
	p.pos++
	return nil
}

func (p *printerState) endJob() error {
	if len(p.pending) != 0 {
		return errData
	}
	if err := p.flush3270(); err != nil {
		return err
	}
	if !p.active {
		return nil
	}
	hasLine := p.rawBytes != 0
	for _, r := range p.line {
		if r != 0 {
			hasLine = true
			break
		}
	}
	if hasLine {
		if err := p.flushLine(true, true); err != nil {
			return err
		}
	}
	if f, ok := p.cfg.Output.(interface{ Flush() error }); ok {
		if err := f.Flush(); err != nil {
			return err
		}
	}
	if p.cfg.EndJob != nil {
		if err := p.cfg.EndJob(); err != nil {
			return err
		}
	}
	p.jobs.Add(1)
	p.active = false
	p.row = 0
	p.pos = p.left
	return nil
}

// closePartial preserves received text without labeling an interrupted job complete.
func (p *printerState) closePartial() error {
	incomplete := p.active || len(p.pending) != 0 || p.used != 0
	err := p.flush3270()
	if err == nil {
		err = p.flushLine(false, false)
	}
	if f, ok := p.cfg.Output.(interface{ Flush() error }); ok {
		err = errors.Join(err, f.Flush())
	}
	if err != nil {
		err = errors.Join(ErrPrinterOutput, err)
	}
	if incomplete {
		err = errors.Join(err, io.ErrUnexpectedEOF)
	}
	return err
}
