package kalium3270

import (
	"strings"
	"time"
	"unicode"

	"github.com/kaliumsoft/Kalium3270/internal/codepage"
	"golang.org/x/text/encoding/charmap"
)

// Color is a 3270 extended color.
type Color uint8

// Extended colors. ColorDefault means the host did not choose one.
const (
	ColorDefault Color = iota
	ColorBlue
	ColorRed
	ColorPink
	ColorGreen
	ColorTurquoise
	ColorYellow
	ColorWhite
	ColorBlack
	ColorDeepBlue
	ColorOrange
	ColorPurple
	ColorPaleGreen
	ColorPaleTurquoise
	ColorGrey
	ColorBrightWhite
)

// Highlight is a 3270 extended highlighting value.
type Highlight uint8

// Highlighting values.
const (
	HighlightNone Highlight = iota
	HighlightBlink
	HighlightReverse
	HighlightUnderline
)

// Cell is one screen position.
type Cell struct {
	DBCS       DBCSState
	Control    rune // printable diagnostic symbol for a display control
	Rune       rune // never a control character; ' ' for nulls, attributes and hidden text
	Color      Color
	Background Color
	Highlight  Highlight
	Underline  bool // the glyph itself is underlined (APL alphabetics)

	Validation byte // mandatory fill, mandatory entry and trigger flags
	Outline    byte // field border flags
	FieldStart bool // the position holds a field attribute
	// The rest describe the field containing the cell; all false on unformatted screens.
	Protected   bool
	Numeric     bool
	Hidden      bool
	Intensified bool
	Modified    bool
}

// Lock is the keyboard state.
type Lock uint8

// Keyboard states.
const (
	Unlocked       Lock = iota
	LockSystem          // waiting for the host
	LockProtected       // operator error: input into a protected position (Reset clears)
	LockNumeric         // operator error: non-numeric input into a numeric field (Reset clears)
	LockOverflow        // operator error: no room to insert into the field (Reset clears)
	LockInput           // a queued key could not be applied (Reset clears)
	LockValidation      // field exit or entry failed
)

// Screen is a snapshot of the display.
type Screen struct {
	PendingKeys  int           // queued operator actions
	ResponseTime time.Duration // time from last AID to keyboard restore
	Partition    byte          // active partition identifier

	Rows, Cols    int
	Transfer      bool   // terminal input is reserved for an IND$FILE operation
	TransferBytes int64  // local bytes processed by that operation
	NVT           bool   // the host is using a text-mode Telnet session
	Cells         []Cell // row-major, Rows*Cols
	Cursor        int    // index into Cells
	Formatted     bool
	Lock          Lock
	Insert        bool   // insert mode is on
	Alarms        uint64 // increments each time the host sounds the alarm
}

// At returns the cell at a zero-based row and column.
func (s Screen) At(row, col int) Cell { return s.Cells[row*s.Cols+col] }

func (s Screen) validGrid() bool {
	return s.Cols > 0 && s.Rows > 0 && len(s.Cells)%s.Cols == 0 && len(s.Cells)/s.Cols == s.Rows
}

// Text returns the screen as Rows lines separated by newlines.
func (s Screen) Text() string {
	var b strings.Builder
	for i, c := range s.Cells {
		if i > 0 && i%s.Cols == 0 {
			b.WriteByte('\n')
		}
		b.WriteRune(c.Rune)
	}
	return b.String()
}

// Field attribute bits.
const (
	faProtected = 0x20
	faNumeric   = 0x10
	faDisplay   = 0x0c // both bits set: non-display
	faIntense   = 0x08
	faMDT       = 0x01
)

// cell is a buffer position. On a field attribute, fg/bg/hl are the field's.
type cell struct {
	validation, outline byte
	primed              bool
	pair                DBCSState
	ch                  byte // EBCDIC
	rune                rune // NVT display character
	ge                  bool // ch is from the graphic escape set (CP310)
	cs                  byte // character-set attribute; zero inherits the field
	bold                bool
	edited              bool // field modified by local input, rather than a host-set MDT
	isFA                bool
	fa                  byte
	fg, bg, hl          byte // raw extended attribute values, 0 = default
}

type screen struct {
	explicit                                     bool
	pid                                          byte
	view                                         viewport
	baseRows, baseCols, baseAltRows, baseAltCols int

	validation               bool
	formatted                bool // any field attribute present in the buffer
	resume                   int  // deferred trigger cursor plus one
	page                     *codepage.MixedPage
	cp                       *charmap.Charmap
	buf                      []cell
	rows, cols               int
	maxRows, maxCols         int // configured maximum size
	defaultRows, defaultCols int
	altRows, altCols         int
	nvt                      bool
	nvtState                 nvtState
	cursor                   int
	lock                     Lock
	aid                      byte
	insert                   bool
	alarms                   uint64
	replyMode                byte
	replyAttrs               []byte
	sscp                     bool // SSCP-LU session active
	sscpStart                int  // start of SSCP-LU operator input
	nullSpace                bool
	dirty                    bool // unformatted buffer modified by local input
}

var modelSizes = map[int][2]int{2: {24, 80}, 3: {32, 80}, 4: {43, 80}, 5: {27, 132}}

func newScreen(model int, cp *charmap.Charmap) *screen {
	s := &screen{cp: cp, maxRows: modelSizes[model][0], maxCols: modelSizes[model][1], aid: aidNone, lock: LockSystem}
	s.defaultRows, s.defaultCols = 24, 80
	s.altRows, s.altCols = s.maxRows, s.maxCols
	s.erase(false)
	return s
}

func (s *screen) erase(alternate bool) {
	s.rows, s.cols = s.defaultRows, s.defaultCols
	if alternate {
		s.rows, s.cols = s.altRows, s.altCols
	}
	s.buf = make([]cell, s.rows*s.cols)
	s.cursor, s.sscp, s.sscpStart = 0, false, 0
	s.nvt, s.nvtState = false, nvtState{}
	s.dirty = false
	s.validation = false
	s.formatted = false
	s.resume = 0
}

func (s *screen) inc(p int) int { return (p + 1) % len(s.buf) }
func (s *screen) dec(p int) int { return (p + len(s.buf) - 1) % len(s.buf) }

// field returns the position of the attribute governing p, wrapping, or -1 if unformatted.
func (s *screen) field(p int) int {
	for range s.buf {
		if s.buf[p].isFA {
			return p
		}
		p = s.dec(p)
	}
	return -1
}

func (s *screen) protected(p int) bool {
	f := s.field(p)
	return f >= 0 && (f == p || s.buf[f].fa&faProtected != 0)
}

func (s *screen) isInputStart(p int) bool {
	c := s.buf[p]
	return c.isFA && c.fa&faProtected == 0 && !s.buf[s.inc(p)].isFA
}

// firstInput returns the first position of the first unprotected field whose
// attribute is at or after from, wrapping, or 0 if there is none.
func (s *screen) firstInput(from int) int {
	p := from
	for range s.buf {
		if s.isInputStart(p) {
			return s.inc(p)
		}
		p = s.inc(p)
	}
	return 0
}

// eraseUnprotected nulls unprotected positions from start up to stop, wrapping
// (start == stop means the whole buffer), in one pass.
func (s *screen) eraseUnprotected(start, stop int) {
	f := s.field(start)
	prot := f >= 0 && s.buf[f].fa&faProtected != 0
	p := start
	for {
		if c := s.buf[p]; c.isFA {
			prot = c.fa&faProtected != 0
		} else if !prot {
			s.buf[p] = cell{}
		}
		if p = s.inc(p); p == stop {
			return
		}
	}
}

func (s *screen) resetMDT(unprotectedOnly bool) {
	s.dirty = false
	for i := range s.buf {
		if c := &s.buf[i]; c.isFA && (!unprotectedOnly || c.fa&faProtected == 0) {
			c.fa &^= faMDT
			c.edited = false
		}
	}
}

func (s *screen) characterSetID() uint32 {
	if s.page != nil {
		return s.page.SingleID
	}
	switch s.cp {
	case charmap.CodePage037:
		return 0x02b90025
	case charmap.CodePage1047:
		return 0x02b90417
	case charmap.CodePage1140:
		return 0x02b70474
	}
	return 0 // Unknown code pages must not advertise an incorrect CGCSGID.
}

func (s *screen) encode(r rune) (cell, bool) {
	if s.page != nil {
		if b, ok := s.page.Encode[r]; ok && b <= 255 {
			return cell{ch: byte(b)}, true
		}
	} else if b, ok := s.cp.EncodeRune(r); ok && b >= 0x40 {
		return cell{ch: b}, true
	}
	for b, v := range codepage.Graphic {
		if v == r && v != 0 {
			return cell{ch: byte(b), ge: true}, true
		}
	}
	return cell{}, false
}

func (s *screen) decode(c cell) rune {
	switch {
	case c.rune != 0:
		return c.rune
	case (c.ge || c.cs == 0xf1) && c.ch >= 0x40:
		if r := codepage.Graphic[c.ch]; r != 0 {
			return r
		}
		return '?'
	case c.ch == 0x1c: // DUP
		return '*'
	case c.ch == 0x1e: // FM
		return ';'
	case c.ch < 0x40:
		return ' '
	}
	// The host is untrusted: control characters must never reach a renderer.
	if s.page != nil {
		return s.page.Decode(uint16(c.ch))
	}
	if r := s.cp.DecodeByte(c.ch); !unicode.IsControl(r) {
		return r
	}
	return ' '
}

func colorOf(v byte) Color {
	if v > 0xf0 {
		return Color(v & 0x0f)
	}
	return ColorDefault
}

func highlightOf(v byte) Highlight {
	switch v {
	case 0xf1:
		return HighlightBlink
	case 0xf2:
		return HighlightReverse
	case 0xf4:
		return HighlightUnderline
	}
	return HighlightNone
}

func pick(a, b byte) byte {
	if a != 0 {
		return a
	}
	return b
}

func (s *screen) snapshot() Screen {
	out := Screen{Partition: s.pid, Rows: s.rows, Cols: s.cols, NVT: s.nvt, Cells: make([]Cell, len(s.buf)), Cursor: s.cursor, Lock: s.lock, Insert: s.insert, Alarms: s.alarms}
	out.Formatted = s.formatted
	var fa cell
	for i, c := range s.buf {
		if c.isFA {
			fa = c
		}
		o := &out.Cells[i]
		o.Rune = ' '
		o.Intensified = c.bold
		o.Color = colorOf(pick(c.fg, fa.fg))
		o.Background = colorOf(pick(c.bg, fa.bg))
		o.Highlight = highlightOf(pick(c.hl, fa.hl))
		o.FieldStart = c.isFA
		if out.Formatted {
			o.Validation, o.Outline = fa.validation, fa.outline
			o.Protected = fa.fa&faProtected != 0
			o.Numeric = fa.fa&faNumeric != 0
			o.Hidden = fa.fa&faDisplay == faDisplay
			o.Intensified = fa.fa&faDisplay == faIntense
			o.Modified = fa.fa&faMDT != 0
		}
		if !c.isFA && !o.Hidden {
			if c.cs == 0 {
				c.cs = fa.cs
			}
			o.DBCS = c.pair
			if !s.nvt && c.pair == SingleByte && !c.ge {
				switch c.ch {
				case 0:
					o.Control = '·'
				case so:
					o.Control = '<'
				case si:
					o.Control = '>'
				}
			}
			switch c.pair {
			case DBCSLead:
				if s.page != nil && s.buf[s.inc(i)].pair == DBCSTrail {
					o.Rune = s.page.Decode(uint16(c.ch)<<8 | uint16(s.buf[s.inc(i)].ch))
				}
			case DBCSTrail:
			default:
				o.Rune = s.decode(c)
			}
			o.Underline = c.pair == SingleByte && (c.ge || c.cs == 0xf1) && codepage.APLUnderlined(c.ch)
		}
	}
	return out
}
