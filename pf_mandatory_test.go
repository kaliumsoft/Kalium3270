package kalium3270

import "testing"

// All 24 program function keys (and Enter) must check mandatory-entry
// fields before submitting the form. PF22-PF24 (0x4a, 0x4b, 0x4c) bypass
// the check because the attention validation condition misses them.
func TestAllPFAIDsCheckMandatoryEntry(t *testing.T) {
	// One unprotected mandatory-entry field; empty, so checkEntry must fail.
	rec := []byte{cmdEW, 2, orderSFE, 3, xaField, 0, xaValidation, MandatoryEntry, orderIC, 0, 0}
	sc := newTest(t, rec)
	for _, aid := range pfAIDs {
		sc.lock = Unlocked
		if _, err := sc.attention(aid); err != ErrValidation {
			t.Fatalf("PF aid %02x: expected ErrValidation, got %v", aid, err)
		}
	}
	sc.lock = Unlocked
	if _, err := sc.attention(aidEnter); err != ErrValidation {
		t.Fatalf("Enter: expected ErrValidation, got %v", err)
	}
}
