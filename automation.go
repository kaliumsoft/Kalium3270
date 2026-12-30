package kalium3270

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Wait checks an immediate snapshot and waits for subsequent changes. The
// predicate runs without session locks. A slow predicate can miss transient states.
func (s *Session) Wait(ctx context.Context, predicate func(Screen) bool) (Screen, error) {
	if predicate == nil {
		return Screen{}, ErrRange
	}
	for {
		if err := ctx.Err(); err != nil {
			return Screen{}, err
		}
		s.waitMu.Lock()
		if s.wake == nil {
			s.wake = make(chan struct{})
		}
		wake := s.wake
		s.waitMu.Unlock()
		sc := s.Snapshot()
		if predicate(sc) {
			return sc, nil
		}
		select {
		case <-ctx.Done():
			return Screen{}, ctx.Err()
		case <-s.done:
			if err := s.Err(); err != nil {
				return Screen{}, err
			}
			return Screen{}, ErrClosed
		case <-wake:
		}
	}
}

// Region extracts a rectangle in host positions, blanking clipped pairs.
func (sc Screen) Region(row, col, rows, cols int) (string, error) {
	if !sc.validGrid() || rows <= 0 || cols <= 0 || row < 0 || col < 0 || row > sc.Rows-rows || col > sc.Cols-cols {
		return "", ErrRange
	}
	var b strings.Builder
	for i := range rows {
		if i != 0 {
			b.WriteByte('\n')
		}
		for j := range cols {
			c := sc.At(row+i, col+j)
			if c.DBCS == DBCSLead && j == cols-1 || c.DBCS == DBCSTrail && j == 0 {
				b.WriteByte(' ')
			} else if c.DBCS != DBCSTrail {
				b.WriteRune(c.Rune)
			}
		}
	}
	return b.String(), nil
}

// FieldText reads the field at row,col, including fields wrapping past address zero.
func (sc Screen) FieldText(row, col int) (string, error) {
	if !sc.validGrid() || row < 0 || row >= sc.Rows || col < 0 || col >= sc.Cols {
		return "", ErrRange
	}
	if !sc.Formatted {
		return "", ErrNotSupported
	}
	p := row*sc.Cols + col
	for range sc.Cells {
		if sc.Cells[p].FieldStart {
			break
		}
		p = (p + len(sc.Cells) - 1) % len(sc.Cells)
	}
	var b strings.Builder
	for range sc.Cells {
		p = (p + 1) % len(sc.Cells)
		c := sc.Cells[p]
		if c.FieldStart {
			break
		}
		if c.DBCS != DBCSTrail {
			b.WriteRune(c.Rune)
		}
	}
	return b.String(), nil
}

// Action performs one step in a macro. Use Wait for host-dependent steps.
type Action func(context.Context, *Session) error

// Macro runs actions in order. Other users of the session can interleave input.
type Macro struct {
	Name  string
	Steps []Action
}

func (m Macro) Run(ctx context.Context, s *Session) error {
	for i, step := range m.Steps {
		err := ctx.Err()
		if err == nil {
			err = s.Err()
		}
		if err == nil {
			if step == nil {
				err = ErrNotSupported
			} else {
				err = step(ctx, s)
			}
		}
		if err != nil {
			return fmt.Errorf("macro %q step %d: %w", m.Name, i+1, err)
		}
	}
	return nil
}

// Key adapts a method expression such as (*Session).Enter.
func Key(f func(*Session) error) Action {
	if f == nil {
		return nil
	}
	return func(_ context.Context, s *Session) error { return f(s) }
}
func Text(text string) Action {
	return func(_ context.Context, s *Session) error { return s.Type(text) }
}
func Position(row, col int) Action {
	return func(_ context.Context, s *Session) error { return s.SetCursor(row, col) }
}
func Until(match func(Screen) bool) Action {
	return func(ctx context.Context, s *Session) error { _, err := s.Wait(ctx, match); return err }
}

// TraceEvent contains metadata only. Code is a Telnet option, a record type,
// or an outbound AID as appropriate. Value holds the option verb or 3270 command.
type TraceEvent struct {
	Time        time.Time
	Kind        string
	Code, Value byte
	Duration    time.Duration
}

func (s *Session) trace(kind string, code, value byte, elapsed time.Duration) {
	if s.traceEvents == nil {
		return
	}
	select {
	case s.traceEvents <- TraceEvent{time.Now(), kind, code, value, elapsed}:
	default:
		s.traceLost.Add(1)
	}
}

// Trace returns a bounded event stream when Config.TraceBuffer is positive.
// Use Done to stop reading. Trace never blocks host or keyboard processing.
func (s *Session) Trace() <-chan TraceEvent { return s.traceEvents }
func (s *Session) DroppedEvents() uint64    { return s.traceLost.Load() }

func (s *Session) operatorEvent(out []byte, err error) {
	if len(out) == 0 || err != nil || s.screen.sscp || s.screen.nvt {
		s.trace("key", 0, 0, 0)
		return
	}
	s.sentAt = time.Now()
	s.trace("aid", s.screen.aid, 0, 0)
}

func (s *Session) responseTime() {
	if !s.sentAt.IsZero() && s.screen.lock == Unlocked {
		s.lastResponse = time.Since(s.sentAt)
		s.sentAt = time.Time{}
		s.trace("restore", 0, 0, s.lastResponse)
	}
}
