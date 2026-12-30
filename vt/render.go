package vt

import (
	"fmt"
	"math"
	"unicode"

	kalium3270 "github.com/kaliumsoft/Kalium3270"
)

const (
	// Alternate screen, no autowrap, SGR mouse, bracketed paste.
	setup    = "\x1b[?1049h\x1b[?7l\x1b[?1000h\x1b[?1006h\x1b[?2004h"
	teardown = "\x1b[?2004l\x1b[?1006l\x1b[?1000l\x1b[0m\x1b[?7h\x1b[?25h\x1b[?1049l"
	// The 3270 background is black, whatever the terminal theme.
	plain = "\x1b[0;40m"
)

// SGR foreground codes by 3270 color; background is +10.
var sgrColors = [...]int{
	kalium3270.ColorBlue: 94, kalium3270.ColorRed: 91, kalium3270.ColorPink: 95, kalium3270.ColorGreen: 92,
	kalium3270.ColorTurquoise: 96, kalium3270.ColorYellow: 93, kalium3270.ColorWhite: 97, kalium3270.ColorBlack: 30,
	kalium3270.ColorDeepBlue: 34, kalium3270.ColorOrange: 33, kalium3270.ColorPurple: 35, kalium3270.ColorPaleGreen: 32,
	kalium3270.ColorPaleTurquoise: 36, kalium3270.ColorGrey: 90, kalium3270.ColorBrightWhite: 97,
}

func style(c kalium3270.Cell) string {
	color := c.Color
	if color == kalium3270.ColorDefault { // the classic 3279 field colors
		switch {
		case c.Protected && c.Intensified:
			color = kalium3270.ColorWhite
		case c.Protected:
			color = kalium3270.ColorBlue
		case c.Intensified:
			color = kalium3270.ColorRed
		default:
			color = kalium3270.ColorGreen
		}
	}
	bg := 40
	if c.Background != kalium3270.ColorDefault {
		bg = sgrColors[c.Background] + 10
	}
	s := fmt.Sprintf("\x1b[0;%d;%d", sgrColors[color], bg)
	if c.Intensified {
		s += ";1"
	}
	switch c.Highlight {
	case kalium3270.HighlightBlink:
		s += ";5"
	case kalium3270.HighlightReverse:
		s += ";7"
	case kalium3270.HighlightUnderline:
		s += ";4"
	}
	if c.Outline&kalium3270.OutlineTop != 0 {
		s += ";53"
	}
	if (c.Underline || c.Outline&kalium3270.OutlineBottom != 0) && c.Highlight != kalium3270.HighlightUnderline {
		s += ";4"
	}
	return s + "m"
}

var lockText = map[kalium3270.Lock]string{
	kalium3270.LockSystem:     "X SYSTEM",
	kalium3270.LockProtected:  "X PROTECTED",
	kalium3270.LockNumeric:    "X NUMERIC",
	kalium3270.LockOverflow:   "X OVERFLOW",
	kalium3270.LockValidation: "X VALIDATE",
	kalium3270.LockInput:      "X INPUT",
}

func (t *Terminal) status(sc kalium3270.Screen, prefix bool) string {
	ins, pre := "", ""
	if sc.Insert {
		ins = "INSERT"
	}
	if prefix {
		pre = "^A"
	}
	t.mu.Lock()
	composing, composeError := t.composing, t.composeError
	t.mu.Unlock()
	if composing {
		pre = "COMPOSE"
	}
	if composeError {
		pre = "X CHARACTER"
	}
	if sc.Transfer {
		pre = fmt.Sprintf("TRANSFER %d bytes", sc.TransferBytes)
	}
	mode := fmt.Sprintf("3270-%d", t.s.Model())
	if sc.NVT {
		mode = "NVT"
	}
	extra := ""
	if sc.PendingKeys > 0 {
		extra = fmt.Sprintf(" TYPEAHEAD %d", sc.PendingKeys)
	}
	if sc.ResponseTime > 0 {
		extra += fmt.Sprintf(" %dms", sc.ResponseTime.Milliseconds())
	}
	return fmt.Sprintf("%s %-8s %-11s %-6s %-2s %02d/%03d", mode, t.s.LUName(), lockText[sc.Lock], ins, pre,
		sc.Cursor/sc.Cols+1, sc.Cursor%sc.Cols+1) + extra
}

// render draws the whole screen as one synchronized update.
func (t *Terminal) render() []byte {
	sc := t.s.Snapshot()
	t.mu.Lock()
	sc = t.frame(sc)
	opt, offset := t.options, t.offset
	rows, cols, prefix := t.rows, t.cols, t.prefix
	t.mu.Unlock()
	if rows == 0 {
		rows = math.MaxInt
	}
	if cols == 0 {
		cols = math.MaxInt
	}

	var out []byte
	if !t.started {
		t.started = true
		out = append(out, setup...)
	}
	out = append(out, "\x1b[?2026h\x1b[?25l"...)
	width := min(sc.Cols, cols)
	// Erasing after a full-width line would remove its last character.
	eraseLine := func(used int) {
		out = append(out, plain...)
		if used < cols {
			out = append(out, "\x1b[K"...)
		}
	}
	for row := range min(sc.Rows, rows) {
		out = fmt.Appendf(out, "\x1b[%d;1H", row+1)
		last := ""
		for col := range width {
			c := sc.At(row, col)
			if c.DBCS == kalium3270.DBCSTrail && col > 0 && sc.At(row, col-1).DBCS == kalium3270.DBCSLead {
				continue
			}
			if c.DBCS == kalium3270.DBCSLead && (col+1 >= width || sc.At(row, col+1).DBCS != kalium3270.DBCSTrail) {
				c.DBCS = kalium3270.SingleByte
				c.Rune = ' '
			}
			if opt.Crosshair && (sc.Cursor/sc.Cols == row || sc.Cursor%sc.Cols == col) {
				c.Highlight = kalium3270.HighlightReverse
			}
			if opt.Uppercase {
				c.Rune = unicode.ToUpper(c.Rune)
			}
			if opt.VisibleControls && !c.Hidden {
				if c.FieldStart {
					c.Rune = '¶'
				} else if c.Control != 0 {
					c.Rune = c.Control
				}
			}
			if s := style(c); s != last {
				out, last = append(out, s...), s
			}
			r := c.Rune
			if !unicode.IsPrint(r) { // never pass anything else to the terminal
				r = ' '
			}
			out = append(out, string(r)...)
			if c.DBCS == kalium3270.DBCSLead && col+2 < width {
				out = fmt.Appendf(out, "\x1b[%d;%dH", row+1, col+3)
			}
		}
		eraseLine(width)
	}
	if rows > sc.Rows {
		line := t.status(sc, prefix)
		if offset > 0 {
			line = fmt.Sprintf("HISTORY %d  %s", offset, line)
		}
		line = line[:min(len(line), cols)]
		out = fmt.Appendf(out, "\x1b[%d;1H%s%s", sc.Rows+1, plain, line)
		eraseLine(len(line))
		if rows > sc.Rows+1 {
			out = fmt.Appendf(out, "\x1b[%d;1H\x1b[J", sc.Rows+2)
		}
	}
	if row, col := sc.Cursor/sc.Cols, sc.Cursor%sc.Cols; offset == 0 && row < rows && col < cols {
		out = fmt.Appendf(out, "\x1b[%d;%dH\x1b[?25h", row+1, col+1)
	}
	out = append(out, "\x1b[?2026l"...)
	if sc.Alarms > t.alarms {
		out = append(out, '\a')
	}
	t.alarms = sc.Alarms
	return out
}
