package vt

import (
	"io"
	"maps"
	"slices"
	"unicode"

	k "github.com/kaliumsoft/Kalium3270"
)

// Options configures one adapter. Command keys follow Alt or Ctrl+A.
// Command callbacks run under the input parser lock and must return promptly.
// Compose entries override the built-in two-key combinations.
type Options struct {
	Keymap                                map[rune]func(*k.Session) error
	Compose                               map[[2]rune]rune
	Paste                                 k.PasteOptions
	Uppercase, VisibleControls, Crosshair bool
	History                               int // number of prior rendered screens to keep, 0 to 128
}

// Configure copies the maps and clears any existing history.
func (t *Terminal) Configure(opt Options) error {
	if opt.History < 0 || opt.History > 128 {
		return k.ErrRange
	}
	for _, r := range opt.Compose {
		if !unicode.IsPrint(r) {
			return k.ErrRange
		}
	}
	opt.Keymap = maps.Clone(opt.Keymap)
	opt.Compose = maps.Clone(opt.Compose)
	t.mu.Lock()
	t.options = opt
	t.history = nil
	t.offset = 0
	t.mu.Unlock()
	t.invalidate()
	return nil
}

// Scroll moves back by n captured screens. Negative values move toward live output.
// While browsing, terminal input is suppressed until Scroll or Live returns to the host.
func (t *Terminal) Scroll(n int) {
	t.mu.Lock()
	t.offset += max(-t.offset, min(n, max(0, len(t.history)-1)-t.offset))
	t.mu.Unlock()
	t.invalidate()
}

// Live returns to the current session display.
func (t *Terminal) Live() {
	t.mu.Lock()
	t.offset = 0
	t.mu.Unlock()
	t.invalidate()
}

// Capture copies the currently selected history frame or the live screen.
func (t *Terminal) Capture() k.Screen {
	t.mu.Lock()
	if t.offset != 0 {
		sc := t.history[len(t.history)-1-t.offset]
		sc.Cells = slices.Clone(sc.Cells)
		t.mu.Unlock()
		return sc
	}
	t.mu.Unlock()
	return t.s.Snapshot()
}

// PrintText exports visible host text as UTF-8.
func (t *Terminal) PrintText(w io.Writer) error {
	text := t.Capture().DisplayText()
	n, err := io.WriteString(w, text)
	if err == nil && n != len(text) {
		return io.ErrShortWrite
	}
	return err
}

// frame runs with mu held. Snapshots belong to the adapter and stay immutable.
func (t *Terminal) frame(sc k.Screen) k.Screen {
	if t.options.History == 0 {
		return sc
	}
	n := len(t.history)
	if n == 0 || !slices.Equal(t.history[n-1].Cells, sc.Cells) || t.history[n-1].Cols != sc.Cols {
		t.history = append(t.history, sc)
		if t.offset > 0 {
			t.offset++
		}
		if len(t.history) > t.options.History+1 {
			t.history[0] = k.Screen{}
			t.history = t.history[1:]
		}
	}
	if t.offset != 0 {
		t.offset = min(t.offset, len(t.history)-1)
		return t.history[len(t.history)-1-t.offset]
	}
	return sc
}
