// Package kalium3270 is a TN3270 / TN3270E client for 3270 mainframe sessions.
package kalium3270

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"

	"golang.org/x/text/encoding/charmap"
)

// Config describes a connection.
type Config struct {
	// Address is host:port. It is not dialed when Conn is set, but still
	// supplies the TLS server name.
	Address string
	// TLS enables TLS. Certificates are verified unless the caller's config says otherwise.
	TLS *tls.Config
	// Conn is an already-open connection to use. Dial takes ownership of it.
	Conn net.Conn
	// Model is the 3270 model: 2 (24x80, the default), 3 (32x80), 4 (43x80) or 5 (27x132).
	Model int
	// LUName optionally requests a specific logical unit.
	LUName string
	// CodePage is the host EBCDIC code page, such as charmap.CodePage1047.
	// The default is charmap.CodePage037.
	CodePage *charmap.Charmap
}

// ErrClosed is returned after the session has ended.
var ErrClosed = errors.New("kalium3270: session closed")

// Session is a connected 3270 terminal. All methods are safe for concurrent use.
type Session struct {
	conn    net.Conn
	br      *bufio.Reader
	model   int
	updates chan struct{}
	ready   chan struct{}
	done    chan struct{}

	wmu sync.Mutex // serializes writes to conn

	mu        sync.Mutex // guards the following
	screen    *screen
	lu        string
	tn3270e   bool
	responses bool
	sysReq    bool
	seq       uint16
	closed    bool
	err       error

	// Negotiation state, owned by the reader goroutine.
	us, them      [256]bool
	requestedLU   string
	sentTType     bool
	functionsDone bool
	readyOnce     sync.Once
}

// Dial connects and completes Telnet negotiation. ctx bounds only Dial; use
// Close to end the session. On error, any supplied Conn is closed.
func Dial(ctx context.Context, cfg Config) (*Session, error) {
	conn := cfg.Conn
	fail := func(err error) (*Session, error) {
		if conn != nil {
			conn.Close()
		}
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return nil, err
	}
	if cfg.Model == 0 {
		cfg.Model = 2
	}
	if cfg.CodePage == nil {
		cfg.CodePage = charmap.CodePage037
	}
	if _, ok := modelSizes[cfg.Model]; !ok {
		return fail(fmt.Errorf("kalium3270: unsupported model %d", cfg.Model))
	}
	if len(cfg.LUName) > 32 || printable([]byte(cfg.LUName)) != cfg.LUName || strings.Contains(cfg.LUName, "@") {
		return fail(errors.New("kalium3270: invalid LU name"))
	}
	if conn == nil {
		var d net.Dialer
		c, err := d.DialContext(ctx, "tcp", cfg.Address)
		if err != nil {
			return fail(err)
		}
		conn = c
	}
	if cfg.TLS != nil {
		tc := cfg.TLS.Clone()
		if tc.ServerName == "" {
			if host, _, err := net.SplitHostPort(cfg.Address); err == nil {
				tc.ServerName = host
			}
		}
		t := tls.Client(conn, tc)
		if err := t.HandshakeContext(ctx); err != nil {
			return fail(err)
		}
		conn = t
	}
	s := &Session{
		conn:        conn,
		br:          bufio.NewReader(conn),
		model:       cfg.Model,
		requestedLU: cfg.LUName,
		screen:      newScreen(cfg.Model, cfg.CodePage),
		updates:     make(chan struct{}, 1),
		ready:       make(chan struct{}),
		done:        make(chan struct{}),
	}
	go s.run()
	select {
	case <-s.ready:
		return s, nil
	case <-s.done:
		return fail(fmt.Errorf("kalium3270: negotiation failed: %w", s.Err()))
	case <-ctx.Done():
		s.Close()
		return nil, ctx.Err()
	}
}

func (s *Session) run() {
	err := s.read()
	s.mu.Lock()
	if s.closed {
		err = ErrClosed
	}
	s.closed, s.err = true, err
	s.mu.Unlock()
	s.conn.Close()
	close(s.done)
	s.changed()
}

func (s *Session) changed() {
	select {
	case s.updates <- struct{}{}:
	default:
	}
}

// Updates receives a value after the screen or session state changes. Changes
// are coalesced: call Snapshot after each receive.
func (s *Session) Updates() <-chan struct{} { return s.updates }

// Done is closed when the session ends.
func (s *Session) Done() <-chan struct{} { return s.done }

// Err returns why the session ended: nil while connected, ErrClosed after Close.
func (s *Session) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// Close disconnects.
func (s *Session) Close() error {
	s.mu.Lock()
	closed := s.closed
	s.closed = true
	s.mu.Unlock()
	if closed {
		return nil
	}
	return s.conn.Close()
}

// Snapshot returns a copy of the screen.
func (s *Session) Snapshot() Screen {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.screen.snapshot()
}

// MaxSize returns the model's alternate screen size, the largest Snapshot can be.
func (s *Session) MaxSize() (rows, cols int) {
	return modelSizes[s.model][0], modelSizes[s.model][1]
}

// Model returns the 3270 model number.
func (s *Session) Model() int { return s.model }

// LUName returns the logical unit assigned by a TN3270E host, or "".
func (s *Session) LUName() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lu
}

// TN3270E reports whether TN3270E was negotiated (otherwise classic TN3270).
func (s *Session) TN3270E() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tn3270e
}

// do runs a local keyboard action.
func (s *Session) do(f func(*screen) error) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	err := f(s.screen)
	s.mu.Unlock()
	s.changed()
	return err
}

// Type enters text at the cursor. It stops at the first character that cannot
// be entered; protected and numeric violations also lock the keyboard.
func (s *Session) Type(text string) error {
	return s.do(func(sc *screen) error { return sc.typeText(text) })
}

// Backspace removes the character before the cursor within the field.
func (s *Session) Backspace() error { return s.do((*screen).backspace) }

// Delete removes the character under the cursor, shifting the field left.
func (s *Session) Delete() error { return s.do((*screen).delete) }

// EraseEOF erases from the cursor to the end of the field.
func (s *Session) EraseEOF() error { return s.do((*screen).eraseEOF) }

// EraseInput erases all input fields.
func (s *Session) EraseInput() error { return s.do((*screen).eraseInput) }

func (s *Session) cursor(f func(*screen)) error {
	return s.do(func(sc *screen) error { f(sc); return nil })
}

// Tab moves to the next input field.
func (s *Session) Tab() error { return s.cursor((*screen).tab) }

// BackTab moves to the start of this or the previous input field.
func (s *Session) BackTab() error { return s.cursor((*screen).backTab) }

// Home moves to the first input field.
func (s *Session) Home() error { return s.cursor((*screen).home) }

// Up moves the cursor up, wrapping.
func (s *Session) Up() error { return s.cursor(func(sc *screen) { sc.move(-sc.cols) }) }

// Down moves the cursor down, wrapping.
func (s *Session) Down() error { return s.cursor(func(sc *screen) { sc.move(sc.cols) }) }

// Left moves the cursor left, wrapping.
func (s *Session) Left() error { return s.cursor(func(sc *screen) { sc.move(-1) }) }

// Right moves the cursor right, wrapping.
func (s *Session) Right() error { return s.cursor(func(sc *screen) { sc.move(1) }) }

// SetCursor moves to a zero-based row and column.
func (s *Session) SetCursor(row, col int) error {
	return s.do(func(sc *screen) error { return sc.setCursor(row, col) })
}

// Reset unlocks the keyboard and leaves insert mode.
func (s *Session) Reset() error {
	return s.cursor(func(sc *screen) { sc.lock, sc.insert = Unlocked, false })
}

// Insert toggles insert mode.
func (s *Session) Insert() error { return s.cursor(func(sc *screen) { sc.insert = !sc.insert }) }

// Newline moves to the first input position of a following line.
func (s *Session) Newline() error { return s.cursor((*screen).newline) }

func (s *Session) attention(aid byte) error {
	var out []byte
	var dataType byte = dt3270
	err := s.do(func(sc *screen) (err error) {
		if sc.sscp {
			dataType = dtSSCP
		}
		out, err = sc.attention(aid)
		return err
	})
	if err != nil || out == nil {
		return err
	}
	return s.sendData(dataType, out)
}

// Enter sends the Enter key.
func (s *Session) Enter() error { return s.attention(aidEnter) }

// Clear erases the screen and tells the host.
func (s *Session) Clear() error { return s.attention(aidClear) }

// PF sends program function key 1 to 24.
func (s *Session) PF(n int) error {
	if n < 1 || n > len(pfAIDs) {
		return ErrRange
	}
	return s.attention(pfAIDs[n-1])
}

// PA sends program attention key 1 to 3.
func (s *Session) PA(n int) error {
	if n < 1 || n > 3 {
		return ErrRange
	}
	return s.attention([3]byte{aidPA1, aidPA2, aidPA3}[n-1])
}

// Attn interrupts the host application. It works while the keyboard is locked.
func (s *Session) Attn() error {
	s.mu.Lock()
	closed, e := s.closed, s.tn3270e
	s.mu.Unlock()
	if closed {
		return ErrClosed
	}
	if e {
		return s.raw(tnIAC, tnIP)
	}
	return s.raw(tnIAC, tnBRK)
}

// SysReq switches between the application and SSCP-LU sessions. It needs the
// TN3270E SYSREQ function.
func (s *Session) SysReq() error {
	s.mu.Lock()
	closed, ok := s.closed, s.sysReq
	s.mu.Unlock()
	switch {
	case closed:
		return ErrClosed
	case !ok:
		return ErrNotSupported
	}
	return s.raw(tnIAC, tnAO)
}
