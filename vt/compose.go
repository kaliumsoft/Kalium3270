package vt

import "golang.org/x/text/unicode/norm"

// Compose starts a two-key character composition. Esc cancels it.
// Accents precede letters: 'e enters é, "u enters ü, and ~n enters ñ.
func (t *Terminal) Compose() {
	t.wmu.Lock()
	defer t.wmu.Unlock()
	t.startCompose()
}

func (t *Terminal) startCompose() {
	t.composeFirst = 0
	t.mu.Lock()
	t.composing, t.composeError = true, false
	t.mu.Unlock()
	t.setPrefix(false)
	t.invalidate()
}

func (t *Terminal) composeKey(r rune) bool {
	t.mu.Lock()
	active := t.composing
	t.mu.Unlock()
	if !active {
		return false
	}
	if t.composeFirst == 0 {
		t.composeFirst = r
		return true
	}
	first := t.composeFirst
	t.cancelCompose()
	text := string([]rune{first, r})
	if accent := map[rune]rune{'\'': 0x301, '`': 0x300, '^': 0x302, '~': 0x303, '"': 0x308, ',': 0x327, 'o': 0x30a}[first]; accent != 0 {
		text = norm.NFC.String(string([]rune{r, accent}))
	}
	if special := map[string]string{"<<": "«", ">>": "»", "ss": "ß", "/o": "ø", "/O": "Ø", "ae": "æ", "AE": "Æ", "oc": "©", "or": "®", "!!": "¡", "??": "¿", "c/": "¢", "L-": "£", "ox": "¤"}[string([]rune{first, r})]; special != "" {
		text = special
	}
	t.mu.Lock()
	if custom, ok := t.options.Compose[[2]rune{first, r}]; ok {
		text = string(custom)
	}
	t.mu.Unlock()
	valid := len([]rune(text)) == 1
	if valid {
		valid = t.s.Type(text) == nil
	}
	if !valid {
		t.mu.Lock()
		t.composeError = true
		t.mu.Unlock()
		t.invalidate()
	}
	return true
}

func (t *Terminal) cancelCompose() {
	t.mu.Lock()
	t.composing, t.composeError = false, false
	t.mu.Unlock()
	t.composeFirst = 0
	t.invalidate()
}
