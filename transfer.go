package kalium3270

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/kaliumsoft/Kalium3270/internal/codepage"
)

// ErrTransferActive prevents terminal input or a second transfer from corrupting an active transfer.
var ErrTransferActive = errors.New("kalium3270: file transfer active")

// TransferConfig describes an IND$FILE operation. Exactly one of Source and
// Destination must be set. Streams remain owned by the caller and must return
// promptly from Read/Write; cancellation cannot interrupt arbitrary caller I/O.
type TransferConfig struct {
	HostFile    string
	Host        string    // "tso" (default), "vm", or "cics"
	Source      io.Reader // upload; PUT may replace existing host data
	Destination io.Writer // download; partial data is retained on error
	Text        bool      // UTF-8 locally, host ASCII translation and CRLF on the wire
	Append      bool      // append on the host (uploads only)
}

// Transfer is an asynchronous IND$FILE operation. Bytes counts local bytes
// read or written, not protocol overhead. Updates are coalesced.
type Transfer struct {
	s        *Session
	cfg      TransferConfig
	ctx      context.Context
	source   *bufio.Reader
	done     chan struct{}
	updates  chan struct{}
	bytes    atomic.Int64
	once     sync.Once
	mu       sync.Mutex
	err      error
	protocol string
	aborting bool
	// The remaining fields belong to the session reader under wmu.
	message       bool
	opened        bool
	record        uint32
	completing    bool
	completionErr error
	lastRequest   uint16
	lastReply     []byte
	eof           bool
	pending       []byte
	lastCR        bool
	quadrant      int
	cutSeq        byte
	cutHaveSeq    bool
}

func (c TransferConfig) command() (string, error) {
	if (c.Source == nil) == (c.Destination == nil) || strings.TrimSpace(c.HostFile) == "" || len(c.HostFile) > 255 || c.Append && c.Source == nil {
		return "", errors.New("kalium3270: invalid transfer configuration")
	}
	for _, r := range c.HostFile {
		if !strings.ContainsRune("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789.$#@_-'()+/ ", r) {
			return "", errors.New("kalium3270: invalid host file name")
		}
	}
	if c.Host == "" {
		c.Host = "tso"
	}
	if c.Host != "tso" && c.Host != "vm" && c.Host != "cics" {
		return "", errors.New("kalium3270: host must be tso, vm, or cics")
	}
	direction := "GET"
	if c.Source != nil {
		direction = "PUT"
	}
	command := "IND$FILE " + direction + " " + c.HostFile
	var options []string
	if c.Text {
		options = append(options, "ASCII", "CRLF")
	} else if c.Host == "cics" {
		options = append(options, "BINARY", "NOCRLF")
	}
	if c.Append {
		options = append(options, "APPEND")
	}
	if c.Host != "tso" {
		command += " (" + strings.Join(options, " ")
	} else if len(options) != 0 {
		command += " " + strings.Join(options, " ")
	}
	return command, nil
}

// StartTransfer enters an IND$FILE command in the current input field and sends
// Enter. The field is cleared only after the command has passed validation.
// Wait for an unlocked 3270 command prompt before calling this method.
func (s *Session) StartTransfer(ctx context.Context, cfg TransferConfig) (*Transfer, error) {
	command, err := cfg.command()
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, ErrClosed
	}
	if s.transfer != nil {
		s.mu.Unlock()
		return nil, ErrTransferActive
	}
	if s.printer != nil || s.parts != nil || s.screen.nvt || s.screen.sscp || s.screen.page != nil && cfg.Text {
		s.mu.Unlock()
		return nil, ErrNotSupported
	}
	if s.screen.lock != Unlocked {
		s.mu.Unlock()
		return nil, ErrLocked
	}
	// Preflight on a copy: an oversized command must not destroy existing input.
	sc := *s.screen
	sc.buf = append([]cell(nil), sc.buf...)
	if sc.protected(sc.cursor) {
		sc.home()
	}
	if sc.protected(sc.cursor) {
		s.mu.Unlock()
		return nil, ErrProtected
	}
	f := sc.field(sc.cursor)
	if f >= 0 {
		sc.cursor = sc.inc(f)
	} else {
		// Unformatted screen: start at address zero so stale input before
		// the cursor is cleared and not prefixed to the transfer command.
		sc.cursor = 0
	}
	if len([]rune(command)) > len(sc.fieldEnd()) {
		s.mu.Unlock()
		return nil, ErrOverflow
	}
	if err := sc.eraseEOF(); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	if err := sc.typeText(command); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	out, err := sc.attention(aidEnter)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	t := &Transfer{s: s, cfg: cfg, ctx: ctx, done: make(chan struct{}), updates: make(chan struct{}, 1), quadrant: -1}
	if cfg.Source != nil {
		t.source = bufio.NewReader(cfg.Source)
	}
	s.keys, s.keyBytes = nil, 0
	s.mu.Unlock()
	if err := s.sendLocked([]byte{dt3270, 0, 0}, out); err != nil {
		t.finish(err)
		s.retireTransfer(t)
		return nil, err
	}
	s.mu.Lock()
	s.screen, s.transfer = &sc, t
	s.mu.Unlock()
	go func() {
		select {
		case <-ctx.Done():
			t.cancel(ctx.Err())
		case <-t.done:
		}
	}()
	s.changed()
	return t, nil
}

func (t *Transfer) Done() <-chan struct{}    { return t.done }
func (t *Transfer) Updates() <-chan struct{} { return t.updates }
func (t *Transfer) Bytes() int64             { return t.bytes.Load() }
func (t *Transfer) Protocol() string         { t.mu.Lock(); defer t.mu.Unlock(); return t.protocol }
func (t *Transfer) Err() error               { t.mu.Lock(); defer t.mu.Unlock(); return t.err }
func (t *Transfer) Wait() error              { <-t.done; return t.Err() }

// Cancel requests a protocol abort. Input remains blocked until the host
// acknowledges the abort; Close can end an unresponsive session.
func (t *Transfer) Cancel() { go t.cancel(context.Canceled) }

func (t *Transfer) finish(err error) {
	t.once.Do(func() { t.mu.Lock(); t.err = err; t.mu.Unlock(); close(t.done) })
	t.changed()
}

func (t *Transfer) changed() {
	select {
	case t.updates <- struct{}{}:
	default:
	}
	t.s.changed()
}

func (s *Session) retireTransfer(t *Transfer) {
	s.mu.Lock()
	if s.transfer == t {
		s.transfer = nil
	}
	s.mu.Unlock()
}

func (t *Transfer) cancel(err error) {
	t.s.wmu.Lock()
	defer t.s.wmu.Unlock()
	t.s.mu.Lock()
	active := t.s.transfer == t && !t.s.closed
	t.s.mu.Unlock()
	if !active {
		return
	}
	t.mu.Lock()
	if t.aborting {
		t.mu.Unlock()
		return
	}
	t.aborting = true
	protocol := t.protocol
	t.mu.Unlock()
	t.finish(err)
	var out []byte
	if protocol == "CUT" {
		out = cutAbort(t.cutSeq)
	} else if protocol == "DFT" {
		out = dftError(t.lastRequest, 0x0100)
	}
	if out != nil {
		if e := t.s.sendLocked([]byte{dt3270, 0, 0}, out); e != nil {
			t.s.Close()
		}
	} else {
		// No transfer channel exists yet; interrupt the IND$FILE command.
		if e := t.s.write([]byte{tnIAC, tnIP}); e != nil {
			t.s.Close()
		}
	}
}

func (t *Transfer) startProtocol(protocol string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.protocol != "" && t.protocol != protocol {
		return errData
	}
	t.protocol = protocol
	return nil
}

func (t *Transfer) fail(err error, request uint16) []byte {
	t.mu.Lock()
	t.aborting = true
	protocol := t.protocol
	t.mu.Unlock()
	t.finish(err)
	if protocol == "CUT" {
		return cutAbort(t.cutSeq)
	}
	return dftError(request, 0x0100)
}

// readData produces transfer ASCII or binary bytes, bounded to one host block.
func (t *Transfer) readData(limit int) ([]byte, error) {
	if t.source == nil {
		return nil, errors.New("kalium3270: host requested upload data during download")
	}
	if !t.cfg.Text {
		b := make([]byte, limit)
		n := 0
		for n < limit {
			nn, err := t.source.Read(b[n:])
			n += nn
			if err == io.EOF {
				t.eof = true
				break
			}
			if err != nil {
				t.eof = true
				t.bytes.Add(int64(n))
				return b[:n], err
			}
		}
		t.bytes.Add(int64(n))
		return b[:n], nil
	}
	var out []byte
	for len(out) < limit {
		if len(t.pending) != 0 {
			n := min(limit-len(out), len(t.pending))
			out = append(out, t.pending[:n]...)
			t.pending = t.pending[n:]
			continue
		}
		if t.eof {
			break
		}
		r, n, err := t.source.ReadRune()
		if err == io.EOF {
			t.eof = true
			break
		}
		if err != nil {
			return nil, err
		}
		if r == utf8.RuneError && n == 1 {
			return nil, ErrUnmappable
		}
		t.bytes.Add(int64(n))
		if r == '\n' && !t.lastCR {
			t.pending = append(t.pending, '\r')
		}
		t.lastCR = r == '\r'
		var b byte
		if r < 0x20 || r >= 0x80 && r < 0x9f {
			b = byte(r)
		} else if r == 0x9f {
			b = 0xff
		} else {
			e, ok := t.s.screen.cp.EncodeRune(r)
			if !ok {
				return nil, fmt.Errorf("%w: %U", ErrUnmappable, r)
			}
			b = codepage.TransferASCII[e]
		}
		t.pending = append(t.pending, b)
	}
	return out, nil
}

func (t *Transfer) writeData(data []byte) error {
	if t.cfg.Destination == nil {
		return errors.New("kalium3270: host sent download data during upload")
	}
	if t.cfg.Text {
		var text []byte
		for _, b := range data {
			if b == '\r' || b == 0x1a {
				continue
			}
			r := rune(b)
			if b == 0xff {
				r = 0x9f
			} else if b >= 0x20 && !(b >= 0x80 && b < 0x9f) {
				r = t.s.screen.cp.DecodeByte(codepage.TransferEBCDIC[b])
			}
			text = utf8.AppendRune(text, r)
		}
		data = text
	}
	n, err := t.cfg.Destination.Write(data)
	t.bytes.Add(int64(n))
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	return err
}

func (t *Transfer) flushDestination() error {
	if f, ok := t.cfg.Destination.(interface{ Flush() error }); ok {
		return f.Flush()
	}
	return nil
}

// finishReply publishes completion only after the final protocol reply is written.
func (t *Transfer) finishReply(err error) {
	if err != nil {
		t.finish(err)
		t.s.retireTransfer(t)
		return
	}
	if t.completing {
		t.finish(t.completionErr)
		t.s.retireTransfer(t)
	}
}
