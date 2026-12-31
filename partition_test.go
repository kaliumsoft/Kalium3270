package kalium3270

import (
	"bytes"
	"github.com/kaliumsoft/Kalium3270/internal/codepage"
	"golang.org/x/text/encoding/charmap"
	"testing"
)

func TestPartitionsAndBindInfo(t *testing.T) {
	s := &Session{screen: newScreen(2, charmap.CodePage037), unlockOnBind: true}
	b := make([]byte, 30)
	b[0], b[10], b[11], b[27], b[28], b[29] = 0x31, 0x82, 0x85, 2, 0xc1, 0xc2
	if err := s.acceptBind(b); err != nil || s.BindInfo().PrimaryLU != "AB" || s.BindInfo().PrimaryRU != 256 || s.screen.lock != Unlocked {
		t.Fatal(err, s.BindInfo())
	}
	for id := byte(1); id <= 2; id++ {
		for _, sf := range [][]byte{{0, 18, sfCreate, id, 0, 0, 0, 4, 0, 80, 0, id - 1, 0, 0, 0, 1, 0, 80}, {0, 7, sfOutbound3270, id, cmdW, 2, 0xc0 + id}} {
			if _, err := s.routeSF(sf); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := s.routeSF([]byte{0, 4, sfActivate, 2}); err != nil {
		t.Fatal(err)
	}
	if sc := s.Snapshot(); sc.Cells[0].Rune != 'A' || sc.Cells[80].Rune != 'B' || sc.Partition != 2 {
		t.Fatal(sc.Cells[0], sc.Cells[80])
	}
	r, err := s.routeSF([]byte{0, 5, sfReadPartition, 1, cmdRB})
	if err != nil || !bytes.Equal(r[:6], []byte{aidSF, 1, 0x47, 0x80, 1, 0x61}) {
		t.Fatalf("%x %v", r, err)
	}
	if _, err = s.routeSF([]byte{0, 8, sfWindow, 1, 0, 4, 0, 0}); err == nil {
		t.Fatal("outside space")
	}
	modify := []byte{0, 24, 0x0f, 0x0a, 0, 1, 0, 0, 0, 0, 0, 0, 0, 3, 0, 0, 0, 2, 0, 40, 0, 0, 0, 0}
	if _, err = s.routeSF(modify); err != nil || s.Snapshot().At(3, 0).Rune != 'A' {
		t.Fatal("resize", err)
	}
	modify[13] = 1
	if _, err = s.routeSF(modify); err == nil || s.Snapshot().At(3, 0).Rune != 'A' {
		t.Fatal("overlap")
	}
	if _, err = s.routeSF([]byte{0, 4, sfDestroy, 2}); err != nil || s.screen.pid != 1 {
		t.Fatal(err)
	}
}
func TestNVTRegionsAndEditing(t *testing.T) {
	s := newScreen(2, charmap.CodePage037)
	s.writeNVT([]byte("A\x1b[2;3r\x1b[2;1Habc\x1b[2G\x1b[P\x1b[31mZ\r\nB\r\nC"))
	if sc := s.snapshot(); sc.Cells[0].Rune != 'A' || sc.Cells[80].Rune != 'B' || sc.Cells[160].Rune != 'C' || sc.Cells[160].Color != ColorRed {
		t.Fatal(sc.Cells[160])
	}
}

// queueKey queues a key via the typeahead queue and reports whether it was
// accepted into the queue.
func queueKey(s *Session, ch byte) bool {
	apply := func(sc *screen) ([]byte, error) {
		if sc.cursor < len(sc.buf) {
			sc.buf[sc.cursor].ch = ch
		}
		return nil, nil
	}
	return s.key(apply, 1) == nil
}

func TestTypeaheadDiscardedOnPartitionActivation(t *testing.T) {
	s := &Session{
		screen:    newScreen(2, charmap.CodePage037),
		typeahead: true,
		updates:   make(chan struct{}, 1),
	}
	if _, err := s.routeSF([]byte{0, 18, sfCreate, 1, 0, 0, 0, 4, 0, 80, 0, 0, 0, 0, 0, 1, 0, 80}); err != nil {
		t.Fatal(err)
	}
	if s.screen.pid != 1 {
		t.Fatalf("partition 1 not active: pid=%d", s.screen.pid)
	}
	s.screen.lock = LockSystem
	if !queueKey(s, 'X') || len(s.keys) != 1 {
		t.Fatalf("expected key queued on locked partition 1, got %d keys", len(s.keys))
	}
	if _, err := s.routeSF([]byte{0, 4, sfActivate, 1}); err != nil {
		t.Fatal(err)
	}
	if len(s.keys) != 0 || s.keyBytes != 0 {
		t.Fatalf("queued input not discarded on partition activation: %d keys", len(s.keys))
	}
}

func TestTypeaheadDiscardedOnPartitionSwitch(t *testing.T) {
	s := &Session{
		screen:    newScreen(2, charmap.CodePage037),
		typeahead: true,
		updates:   make(chan struct{}, 1),
	}
	for _, pid := range []byte{1, 2} {
		if _, err := s.routeSF([]byte{0, 18, sfCreate, pid, 0, 0, 0, 4, 0, 80, 0, pid - 1, 0, 0, 0, 1, 0, 80}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.routeSF([]byte{0, 4, sfActivate, 1}); err != nil {
		t.Fatal(err)
	}
	if s.screen.pid != 1 {
		t.Fatalf("partition 1 not active")
	}
	s.screen.lock = LockSystem
	if !queueKey(s, 'X') || len(s.keys) != 1 {
		t.Fatalf("expected key queued on locked partition 1, got %d keys", len(s.keys))
	}
	if _, err := s.routeSF([]byte{0, 4, sfActivate, 2}); err != nil {
		t.Fatal(err)
	}
	if len(s.keys) != 0 || s.keyBytes != 0 {
		t.Fatalf("queued input not discarded on partition switch: %d keys", len(s.keys))
	}
}

func TestTypeaheadDiscardedOnPartitionDestroy(t *testing.T) {
	s := &Session{
		screen:    newScreen(2, charmap.CodePage037),
		typeahead: true,
		updates:   make(chan struct{}, 1),
	}
	if _, err := s.routeSF([]byte{0, 18, sfCreate, 1, 0, 0, 0, 4, 0, 80, 0, 0, 0, 0, 0, 1, 0, 80}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.routeSF([]byte{0, 4, sfActivate, 1}); err != nil {
		t.Fatal(err)
	}
	s.screen.lock = LockSystem
	if !queueKey(s, 'X') || len(s.keys) != 1 {
		t.Fatalf("expected key queued on locked partition 1, got %d keys", len(s.keys))
	}
	if _, err := s.routeSF([]byte{0, 4, sfDestroy, 1}); err != nil {
		t.Fatal(err)
	}
	if len(s.keys) != 0 || s.keyBytes != 0 {
		t.Fatalf("queued input not discarded on partition destruction: %d keys", len(s.keys))
	}
}

func FuzzViewport(f *testing.F) {
	f.Add([]byte{0, 4, sfCreate, 1}, []byte{0, 8, sfWindow, 1, 0, 0, 0, 0})
	f.Add([]byte{0, 10, sfCreate, 0, 0, 0, 0, 1, 0, 1}, []byte{0, 7, sfOutbound3270, 0, cmdW, 2, orderIC})
	f.Fuzz(func(t *testing.T, a, b []byte) {
		s := &Session{screen: newScreen(2, charmap.CodePage037)}
		s.screen.page = codepage.Mixed[930]
		for _, field := range [][]byte{a, b} {
			if len(field) < 3 || len(field) > 4096 {
				continue
			}
			if _, err := s.routeSF(field); err != nil {
				continue
			}
			sc := s.Snapshot()
			if sc.Cursor < 0 || sc.Cursor >= len(sc.Cells) {
				t.Fatal(sc.Cursor)
			}
		}
	})
}
