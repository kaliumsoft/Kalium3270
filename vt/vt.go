// Package vt presents a 3270 session as an xterm-compatible byte stream, for
// use as the connection behind a terminal widget.
package vt

import (
	"errors"
	"io"
	"sync"
	"time"

	kalium3270 "github.com/kaliumsoft/Kalium3270"
)

// session is what the adapter needs from *kalium3270.Session.
type session interface {
	Snapshot() kalium3270.Screen
	Updates() <-chan struct{}
	Done() <-chan struct{}
	Err() error
	Close() error
	Model() int
	LUName() string

	Type(string) error
	SetCursor(row, col int) error
	Backspace() error
	Delete() error
	EraseEOF() error
	EraseInput() error
	Insert() error
	Newline() error
	Tab() error
	BackTab() error
	Home() error
	Up() error
	Down() error
	Left() error
	Right() error
	Reset() error
	Enter() error
	Clear() error
	PF(int) error
	PA(int) error
	Attn() error
	SysReq() error
	Dup() error
	FieldMark() error
	CursorSelect() error
	NextWord() error
	PreviousWord() error
	DeleteWord() error
}

// Terminal draws a session with VT escapes (Read) and turns terminal input into
// 3270 actions (Write).
type Terminal struct {
	s      session
	redraw chan struct{}

	mu              sync.Mutex // guards the following
	rows, cols      int        // terminal size; 0 means unknown, do not clip
	prefix          bool       // the command prefix was typed
	composing       bool
	composeError    bool
	transferHandler func()
	options         Options
	history         []kalium3270.Screen
	offset          int

	rmu     sync.Mutex // guards the reader's state
	pending []byte
	alarms  uint64
	started bool
	eof     bool

	wmu          sync.Mutex // guards the input parser
	in           []byte     // an incomplete key
	esc          *time.Timer
	gen          uint64 // changes on each Write, to disarm a late timer
	composeFirst rune
	pasteState
}

// New adapts a connected session to a terminal of the given size.
func New(s *kalium3270.Session, rows, cols uint16) *Terminal { return newTerminal(s, rows, cols) }

// SetTransferHandler binds Alt+t / Ctrl+A then t to an application's file
// transfer UI. It is never invoked by bracketed paste. The handler must return
// promptly; start file/network work in a goroutine.
func (t *Terminal) SetTransferHandler(handler func()) {
	t.mu.Lock()
	t.transferHandler = handler
	t.mu.Unlock()
}

func newTerminal(s session, rows, cols uint16) *Terminal {
	t := &Terminal{s: s, rows: int(rows), cols: int(cols), redraw: make(chan struct{}, 1)}
	t.invalidate()
	return t
}

func (t *Terminal) invalidate() {
	select {
	case t.redraw <- struct{}{}:
	default:
	}
}

// Read returns VT output. After the session ends it returns the sequences that
// restore the terminal, then io.EOF.
func (t *Terminal) Read(p []byte) (int, error) {
	t.rmu.Lock()
	defer t.rmu.Unlock()
	for len(t.pending) == 0 {
		if t.eof {
			return 0, io.EOF
		}
		select {
		case <-t.s.Done():
			t.eof = true
			if t.started {
				t.pending = []byte(teardown)
			}
			continue
		default:
		}
		select {
		case <-t.s.Updates():
		case <-t.redraw:
		case <-t.s.Done():
			continue
		}
		t.pending = t.render()
	}
	n := copy(p, t.pending)
	t.pending = t.pending[n:]
	return n, nil
}

// Resize sets the terminal size and redraws.
func (t *Terminal) Resize(rows, cols uint16) error {
	t.mu.Lock()
	t.rows, t.cols = int(rows), int(cols)
	t.mu.Unlock()
	t.invalidate()
	return nil
}

// Close ends the session, which unblocks Read.
func (t *Terminal) Close() error { return t.s.Close() }

// Wait blocks until the session ends. It returns nil if it was closed by
// either side.
func (t *Terminal) Wait() error {
	<-t.s.Done()
	if err := t.s.Err(); !errors.Is(err, kalium3270.ErrClosed) && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}
