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
	"sync/atomic"
	"time"

	"github.com/kaliumsoft/Kalium3270/internal/codepage"
	"golang.org/x/text/encoding/charmap"
)

// Config describes a connection.
type Config struct {
	// TraceBuffer enables metadata tracing for up to 65536 buffered events.
	TraceBuffer int
	// Address is host:port. It is not dialed when Conn is set, but still
	// supplies the TLS server name.
	Address string
	// TLS enables TLS. With StartTLS, it configures the upgrade instead.
	// Certificates are verified unless the caller's config says otherwise.
	TLS *tls.Config
	// StartTLS requires a Telnet STARTTLS upgrade before returning a session.
	StartTLS bool
	// Rows and Cols set an oversized alternate screen; both must be set.
	// Dimensions must be at least 24x80 and contain at most 16383 cells.
	Rows, Cols int
	// Typeahead queues keys while waiting for the host, up to 64 KiB/1024 actions.
	// Reset discards queued keys. The default returns ErrLocked instead.
	Typeahead bool
	// UnlockOnBind enables operator input immediately after a valid BIND.
	UnlockOnBind bool
	// NullSpace preserves leading/embedded nulls in edited fields as spaces and
	// allows insertion into trailing spaces. Default: standard null suppression.
	NullSpace bool
	// Conn is an already-open connection to use. Dial takes ownership of it.
	Conn net.Conn
	// Model is the 3270 model: 2 (24x80, the default), 3 (32x80), 4 (43x80) or 5 (27x132).
	Model int
	// LUName optionally requests a specific logical unit.
	LUName string
	// LUNames tries resources in order after an LU-related rejection.
	// Use either LUName or LUNames; an empty entry requests any available LU.
	LUNames []string
	// DisableTN3270E forces classic TN3270 negotiation.
	DisableTN3270E bool
	// TerminalType overrides the generated terminal identity in both protocols.
	TerminalType string
	// Printer selects a dedicated IBM 3287 connection instead of a display.
	Printer *PrinterConfig
	// CodePage is the host EBCDIC code page, such as charmap.CodePage1047.
	// The default is charmap.CodePage037.
	CodePage *charmap.Charmap
	// CCSID selects a mixed EBCDIC display code page (930, 933, 935, 937 or 939).
	CCSID int
}

// ErrClosed is returned after the session has ended.
var ErrClosed = errors.New("kalium3270: session closed")

// Session is a connected 3270 terminal. All methods are safe for concurrent use.
type Session struct {
	waitMu       sync.Mutex
	wake         chan struct{}
	traceEvents  chan TraceEvent
	traceLost    atomic.Uint64
	sentAt       time.Time
	lastResponse time.Duration
	conn         net.Conn
	br           *bufio.Reader
	model        int
	updates      chan struct{}
	ready        chan struct{}
	done         chan struct{}

	wmu sync.Mutex // serializes writes to conn

	mu           sync.Mutex // guards the following
	screen       *screen
	parts        map[byte]*screen
	bindInfo     BindInfo
	unlockOnBind bool
	lu           string
	tn3270e      bool
	responses    bool
	remoteEcho   bool
	sysReq       bool
	seq          uint16
	closed       bool
	err          error
	typeahead    bool
	keys         []queuedKey
	keyBytes     int
	transfer     *Transfer
	printer      *printerState

	// Negotiation state, owned by the reader goroutine.
	us, them       [256]bool
	requestedLU    string
	luNames        []string
	luIndex        int
	disableTN3270E bool
	terminalType   string
	tlsConfig      *tls.Config
	tlsContext     context.Context
	startTLS       bool
	secure         bool
	sentTType      bool
	functionsDone  bool
	readyOnce      sync.Once
}

// Dial connects and completes 3270 negotiation or receives initial NVT text.
// ctx bounds only Dial; use Close to end the session. On error, any supplied Conn is closed.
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
	if cfg.TraceBuffer < 0 || cfg.TraceBuffer > 65536 {
		return fail(ErrRange)
	}
	if cfg.Model == 0 {
		cfg.Model = 2
	}
	if cfg.CCSID != 0 && (codepage.Mixed[cfg.CCSID] == nil || cfg.CodePage != nil || cfg.Printer != nil) {
		return fail(fmt.Errorf("kalium3270: invalid display CCSID %d or conflicting CodePage/Printer", cfg.CCSID))
	}
	if cfg.CodePage == nil {
		cfg.CodePage = charmap.CodePage037
	}
	if _, ok := modelSizes[cfg.Model]; !ok {
		return fail(fmt.Errorf("kalium3270: unsupported model %d", cfg.Model))
	}
	if cfg.LUName != "" && len(cfg.LUNames) != 0 || len(cfg.LUNames) > 64 {
		return fail(errors.New("kalium3270: use LUName or up to 64 LUNames"))
	}
	lus := append([]string(nil), cfg.LUNames...)
	if len(lus) == 0 {
		lus = []string{cfg.LUName}
	}
	for _, lu := range lus {
		if len(lu) > 32 || printable([]byte(lu)) != lu || strings.Contains(lu, "@") {
			return fail(errors.New("kalium3270: invalid LU name"))
		}
	}
	if len(cfg.TerminalType) > 40 {
		return fail(errors.New("kalium3270: invalid terminal type"))
	}
	for _, r := range cfg.TerminalType {
		if !strings.ContainsRune("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789._-", r) {
			return fail(errors.New("kalium3270: invalid terminal type"))
		}
	}
	if (cfg.Rows != 0 || cfg.Cols != 0) && !validSize(cfg.Rows, cfg.Cols) {
		return fail(errors.New("kalium3270: invalid oversized screen dimensions"))
	}
	if cfg.Printer != nil {
		if cfg.Printer.Output == nil {
			return fail(errors.New("kalium3270: printer output is required"))
		}
		if cfg.Printer.Associate && (cfg.DisableTN3270E || len(lus) == 0) {
			return fail(errors.New("kalium3270: printer association requires TN3270E and an LU name"))
		}
		if cfg.Printer.Associate {
			for _, lu := range lus {
				if lu == "" {
					return fail(errors.New("kalium3270: printer association requires an LU name"))
				}
			}
		}
	}
	if conn == nil {
		var d net.Dialer
		c, err := d.DialContext(ctx, "tcp", cfg.Address)
		if err != nil {
			return fail(err)
		}
		conn = c
	}
	var tc *tls.Config
	if cfg.TLS != nil || cfg.StartTLS {
		tc = &tls.Config{}
		if cfg.TLS != nil {
			tc = cfg.TLS.Clone()
		}
		if tc.ServerName == "" {
			if host, _, err := net.SplitHostPort(cfg.Address); err == nil {
				tc.ServerName = host
			}
		}
		if !cfg.StartTLS {
			t := tls.Client(conn, tc)
			if err := t.HandshakeContext(ctx); err != nil {
				return fail(err)
			}
			conn = t
		}
	}
	s := &Session{
		conn:         conn,
		br:           bufio.NewReader(conn),
		model:        cfg.Model,
		typeahead:    cfg.Typeahead,
		unlockOnBind: cfg.UnlockOnBind,
		requestedLU:  lus[0],
		luNames:      lus, disableTN3270E: cfg.DisableTN3270E, terminalType: cfg.TerminalType,
		tlsConfig: tc, tlsContext: ctx, startTLS: cfg.StartTLS, secure: tc != nil && !cfg.StartTLS,
		screen:  newScreen(cfg.Model, cfg.CodePage),
		updates: make(chan struct{}, 1),
		ready:   make(chan struct{}),
		done:    make(chan struct{}),
	}
	if cfg.TraceBuffer > 0 {
		s.traceEvents = make(chan TraceEvent, cfg.TraceBuffer)
	}
	if cfg.Rows != 0 {
		s.screen.maxRows, s.screen.maxCols = cfg.Rows, cfg.Cols
		s.screen.altRows, s.screen.altCols = cfg.Rows, cfg.Cols
	}
	if cfg.Printer != nil {
		s.printer = newPrinter(*cfg.Printer, cfg.CodePage)
	}
	s.screen.page = codepage.Mixed[cfg.CCSID]
	s.screen.nullSpace = cfg.NullSpace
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
	closed := s.closed
	s.mu.Unlock()
	var printErr error
	if s.printer != nil && s.printer.failure == nil && (closed || err != nil) {
		// Flush partial output on any session end, including transport
		// failures such as a TCP reset (which is not io.EOF), so an
		// acknowledged print job is not erased from the spool.
		printErr = s.printer.closePartial()
	}
	s.mu.Lock()
	if s.closed {
		err = ErrClosed
	}
	err = errors.Join(err, printErr)
	s.closed, s.err = true, err
	transfer := s.transfer
	s.transfer = nil
	s.keys, s.keyBytes = nil, 0
	s.mu.Unlock()
	if transfer != nil {
		transfer.finish(err)
	}
	s.conn.Close()
	close(s.done)
	s.changed()
}

func (s *Session) changed() {
	s.waitMu.Lock()
	if s.wake != nil {
		close(s.wake)
		s.wake = nil
	}
	s.waitMu.Unlock()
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
	closed, conn := s.closed, s.conn
	s.closed = true
	s.keys, s.keyBytes = nil, 0
	s.mu.Unlock()
	if closed {
		return nil
	}
	return conn.Close()
}

// Snapshot returns a copy of the screen.
func (s *Session) Snapshot() Screen {
	s.mu.Lock()
	defer s.mu.Unlock()
	sc := s.visible()
	sc.PendingKeys = len(s.keys)
	sc.ResponseTime = s.lastResponse
	if s.transfer != nil {
		sc.Transfer, sc.TransferBytes = true, s.transfer.Bytes()
	}
	return sc
}

// MaxSize returns the configured maximum screen size, the largest Snapshot can be.
func (s *Session) MaxSize() (rows, cols int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.screen.maxRows, s.screen.maxCols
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
	return s.key(func(sc *screen) ([]byte, error) { return nil, sc.editMixed(func() error { return f(sc) }) }, 1)
}

// Type enters text at the cursor. It stops at the first character that cannot
// be entered; protected and numeric violations also lock the keyboard.
func (s *Session) Type(text string) error {
	if ok, err := s.sendNVT(text); ok {
		return err
	}
	return s.key(func(sc *screen) ([]byte, error) {
		out, remain, err := sc.enterText(text)
		if remain != "" {
			if s.typeahead {
				// A trigger field locked the keyboard: queue the rest of the
				// input so it is applied after the host replies and the cursor
				// is restored to the resume point.
				s.keys = append(s.keys, queuedKey{
					apply: func(sc *screen) ([]byte, error) {
						out, _, err := sc.enterText(remain)
						return out, err
					},
					bytes: len(remain) + 1,
				})
				s.keyBytes += len(remain) + 1
			} else {
				// Send the trigger AID the host is waiting for, then report
				// that the rest of the input did not go out.
				return out, errors.New("kalium3270: partial input after trigger field")
			}
		}
		return out, err
	}, len(text)+1)
}

// Backspace removes the character before the cursor within the field.
func (s *Session) Backspace() error {
	if ok, err := s.sendNVT("\b"); ok {
		return err
	}
	return s.do((*screen).backspace)
}

// Delete removes the character under the cursor, shifting the field left.
func (s *Session) Delete() error {
	if ok, err := s.sendNVT("\x1b[3~"); ok {
		return err
	}
	return s.do((*screen).delete)
}

// EraseEOF erases from the cursor to the end of the field.
func (s *Session) EraseEOF() error { return s.do((*screen).eraseEOF) }

// EraseInput erases all input fields.
func (s *Session) EraseInput() error { return s.do((*screen).eraseInput) }

func (s *Session) cursor(f func(*screen)) error {
	return s.do(func(sc *screen) error { f(sc); sc.alignCursor(); return nil })
}

// Tab moves to the next input field.
func (s *Session) Tab() error {
	if ok, err := s.sendNVT("\t"); ok {
		return err
	}
	return s.cursor((*screen).tab)
}

// BackTab moves to the start of this or the previous input field.
func (s *Session) BackTab() error {
	if ok, err := s.sendNVT("\x1b[Z"); ok {
		return err
	}
	return s.cursor((*screen).backTab)
}

// Home moves to the first input field.
func (s *Session) Home() error {
	if ok, err := s.sendNVT("\x1b[H"); ok {
		return err
	}
	return s.cursor((*screen).home)
}

// Up moves the cursor up, wrapping.
func (s *Session) Up() error {
	if ok, err := s.sendNVT("\x1b[A"); ok {
		return err
	}
	return s.cursor(func(sc *screen) { sc.move(-sc.cols) })
}

// Down moves the cursor down, wrapping.
func (s *Session) Down() error {
	if ok, err := s.sendNVT("\x1b[B"); ok {
		return err
	}
	return s.cursor(func(sc *screen) { sc.move(sc.cols) })
}

// Left moves the cursor left, wrapping.
func (s *Session) Left() error {
	if ok, err := s.sendNVT("\x1b[D"); ok {
		return err
	}
	return s.cursor(func(sc *screen) { sc.move(-1) })
}

// Right moves the cursor right, wrapping.
func (s *Session) Right() error {
	if ok, err := s.sendNVT("\x1b[C"); ok {
		return err
	}
	return s.cursor(func(sc *screen) { sc.move(1) })
}

// SetCursor moves to a zero-based row and column.
func (s *Session) SetCursor(row, col int) error {
	return s.do(func(sc *screen) error {
		if sc.explicit {
			v := sc.view
			if row < v.top || row >= v.top+v.rows || col < v.left || col >= v.left+v.cols {
				return ErrRange
			}
			row, col = row-v.top+v.row, col-v.left+v.col
		}
		return sc.setCursor(row, col)
	})
}

// Reset unlocks the keyboard and leaves insert mode.
func (s *Session) Reset() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	s.keys, s.keyBytes = nil, 0
	s.sentAt = time.Time{}
	s.screen.resume = 0
	s.screen.lock, s.screen.insert = Unlocked, false
	s.mu.Unlock()
	s.changed()
	return nil
}

// Insert toggles insert mode.
func (s *Session) Insert() error { return s.cursor(func(sc *screen) { sc.insert = !sc.insert }) }

// Newline moves to the first input position of a following line.
func (s *Session) Newline() error {
	if ok, err := s.sendNVT("\r\n"); ok {
		return err
	}
	return s.cursor((*screen).newline)
}

func (s *Session) attention(aid byte) error {
	return s.key(func(sc *screen) ([]byte, error) {
		if sc.nvt {
			return nil, ErrNotSupported
		}
		return sc.attention(aid)
	}, 1)
}

// Enter sends the Enter key.
func (s *Session) Enter() error {
	if ok, err := s.sendNVT("\r\n"); ok {
		return err
	}
	return s.attention(aidEnter)
}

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

// Dup inserts a duplicate marker and moves to the next input field.
func (s *Session) Dup() error { return s.do(func(sc *screen) error { return sc.special(0x1c, true) }) }

// FieldMark inserts a field-mark character and advances the cursor.
func (s *Session) FieldMark() error {
	return s.do(func(sc *screen) error { return sc.special(0x1e, false) })
}

// CursorSelect selects the light-pen field at the cursor.
func (s *Session) CursorSelect() error { return s.key((*screen).cursorSelect, 1) }

// NextWord moves to the next word in an input field, wrapping.
func (s *Session) NextWord() error { return s.cursor(func(sc *screen) { sc.word(1) }) }

// PreviousWord moves to the start of the preceding word, wrapping.
func (s *Session) PreviousWord() error { return s.cursor(func(sc *screen) { sc.word(-1) }) }

// DeleteWord deletes blanks and the word before the cursor within the field.
func (s *Session) DeleteWord() error {
	if ok, err := s.sendNVT("\x17"); ok {
		return err
	}
	return s.do((*screen).deleteWord)
}
