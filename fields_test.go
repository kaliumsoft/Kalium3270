package kalium3270

import (
	"bytes"
	"testing"
)

func TestValidationAndTrigger(t *testing.T) {
	sc := newTest(t, []byte{cmdEW, 2, orderSFE, 3, xaField, 0, xaValidation, 7, xaOutline, 15, orderIC, 0, 0, orderSF, faProtected, orderSF, 0})
	if c := sc.snapshot().Cells[1]; c.Outline != 15 || c.Validation != 7 {
		t.Fatal(c)
	}
	if _, err := sc.attention(aidEnter); err != ErrValidation || sc.lock != LockValidation {
		t.Fatal(err)
	}
	sc.lock = Unlocked
	if err := sc.typeText("A"); err != nil {
		t.Fatal(err)
	}
	if _, err := sc.checkedKey(func(sc *screen) ([]byte, error) { sc.tab(); return nil, nil }); err != ErrValidation || sc.cursor != 2 {
		t.Fatal(err, sc.cursor)
	}
	sc.lock = Unlocked
	out, err := sc.checkedKey(func(sc *screen) ([]byte, error) { return nil, sc.typeText("B") })
	if err != nil || !bytes.Equal(out, []byte{0x7f, 0x40, 0xc2, orderSBA, 0x40, 0xc1, 0xc1, 0xc2}) {
		t.Fatalf("%x %v", out, err)
	}
	if _, err := sc.apply([]byte{cmdW, 2}); err != nil || sc.cursor != 4 {
		t.Fatal(sc.cursor, err)
	}
}
