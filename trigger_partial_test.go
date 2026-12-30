package kalium3270

import (
	"bytes"
	"testing"
)

// One-character trigger field (validation = Trigger | MandatoryEntry | MandatoryFill),
// cursor starts inside it.
func triggerFieldScreen(t *testing.T) *screen {
	t.Helper()
	return newTest(t, []byte{cmdEW, 2, orderSFE, 3, xaField, 0, xaValidation, 7, xaOutline, 15, orderIC, 0, 0, orderSF, faProtected, orderSF, 0})
}

func TestTypeTriggerFieldQueuesRemaining(t *testing.T) {
	sc := triggerFieldScreen(t)
	sc.lock = Unlocked
	s := &Session{
		screen:    sc,
		typeahead: true,
		updates:   make(chan struct{}, 1),
		conn:      dummyConn{},
	}
	if err := s.Type("ABC"); err != nil {
		t.Fatal(err)
	}
	if s.screen.lock != LockSystem {
		t.Fatalf("keyboard not locked after trigger: %v", s.screen.lock)
	}
	if len(s.keys) != 1 {
		t.Fatalf("expected remaining text queued, got %d pending keys", len(s.keys))
	}
	// 'AB' was applied before the trigger fired; only 'C' remains queued.
	if s.keyBytes != len("C")+1 {
		t.Fatalf("expected %d queued bytes, got %d", len("C")+1, s.keyBytes)
	}
	// remaining text ('C') must not have been applied before the host replies.
	snap := s.Snapshot()
	if bytes.IndexRune([]byte(snap.Text()), 'C') >= 0 {
		t.Fatalf("remaining text applied before host reply: %q", snap.Text())
	}
}

func TestTypeTriggerFieldSendsTriggerWithoutTypeahead(t *testing.T) {
	sc := triggerFieldScreen(t)
	sc.lock = Unlocked
	s := &Session{
		screen:  sc,
		updates: make(chan struct{}, 1),
		conn:    dummyConn{},
	}
	// typeahead is false: the trigger AID must still be sent and the
	// remainder reported as partial input.
	if err := s.Type("ABC"); err == nil {
		t.Fatal("expected partial-input error without typeahead")
	}
	if s.screen.lock != LockSystem {
		t.Fatalf("keyboard not locked after trigger: %v", s.screen.lock)
	}
	if len(s.keys) != 0 {
		t.Fatalf("expected no queued keys without typeahead, got %d", len(s.keys))
	}
	// Trigger fired on field exit; the remainder ('C') was not applied.
	if sc.buf[3].ch != 0 {
		t.Fatalf("remainder applied before host reply: buf[3]=%#x", sc.buf[3].ch)
	}
}
