package kalium3270

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
)

func TestIndependentWaiters(t *testing.T) {
	s := &Session{screen: newTest(t, []byte{cmdEW, 2, orderSF, 0, orderIC, 0, 0, orderSF, faDisplay, 0xc1, orderSF, faProtected}), updates: make(chan struct{}, 1), done: make(chan struct{}), traceEvents: make(chan TraceEvent, 1)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var wg sync.WaitGroup
	ready := make(chan struct{}, 2)
	for range 2 {
		wg.Go(func() {
			first := true
			_, err := s.Wait(ctx, func(sc Screen) bool {
				if first {
					ready <- struct{}{}
					first = false
				}
				_ = s.Snapshot()
				f, _ := sc.FieldText(0, 1)
				return f == "AB"
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	<-ready
	<-ready
	m := Macro{"fill", []Action{Position(0, 1), Text("AB"), Until(func(sc Screen) bool { return sc.Cells[1].Rune == 'A' })}}
	if err := m.Run(ctx, s); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	if len(s.updates) != 1 || s.DroppedEvents() != 1 {
		t.Fatal("notifications or trace")
	}
	if r, err := s.Snapshot().Region(0, 0, 1, 6); err != nil || r != " AB   " {
		t.Fatal(r, err)
	}
	cancel()
	if err := m.Run(ctx, s); !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "step 1") {
		t.Fatal(err)
	}
}
