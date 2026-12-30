package kalium3270

type queuedKey struct {
	apply func(*screen) ([]byte, error)
	bytes int
}

// discardQueuedInput removes any keys held in the typeahead queue. It is
// called whenever the active partition changes or is replaced, so queued
// input cannot be applied to the wrong screen.
func (s *Session) discardQueuedInput() {
	s.keys, s.keyBytes = nil, 0
}

func (s *Session) key(apply func(*screen) ([]byte, error), size int) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	defer s.changed()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	if s.transfer != nil {
		s.mu.Unlock()
		return ErrTransferActive
	}
	if s.printer != nil {
		s.mu.Unlock()
		return ErrNotSupported
	}
	if s.typeahead && !s.screen.nvt && (s.screen.lock == LockSystem || len(s.keys) != 0) {
		if size > (64<<10)-s.keyBytes || len(s.keys) >= 1024 {
			s.keys, s.keyBytes = nil, 0
			s.screen.lock = LockOverflow
			s.mu.Unlock()
			return ErrOverflow
		}
		s.keys = append(s.keys, queuedKey{apply, size})
		s.keyBytes += size
		s.mu.Unlock()
		return nil
	}
	dataType := byte(dt3270)
	if s.screen.sscp {
		dataType = dtSSCP
	}
	out, err := s.screen.checkedKey(apply)
	s.operatorEvent(out, err)
	s.screen.pan()
	out = s.screen.inbound(out)
	s.mu.Unlock()
	if out != nil {
		// Host-bound data (for example a trigger-field AID) is sent even when
		// the action also carries an error, such as partial input after a
		// trigger field. Suppressing it would leave the keyboard locked while
		// the host waits for the AID.
		if serr := s.sendLocked([]byte{dataType, 0, 0}, out); serr != nil {
			return serr
		}
	}
	return err
}

// drainKeys runs under wmu, after all replies to the host record have been sent.
func (s *Session) drainKeys() error {
	for {
		s.mu.Lock()
		if s.closed || s.screen.lock != Unlocked || len(s.keys) == 0 {
			s.mu.Unlock()
			return nil
		}
		k := s.keys[0]
		s.keys[0] = queuedKey{}
		s.keys = s.keys[1:]
		s.keyBytes -= k.bytes
		dataType := byte(dt3270)
		if s.screen.sscp {
			dataType = dtSSCP
		}
		out, err := s.screen.checkedKey(k.apply)
		s.operatorEvent(out, err)
		s.screen.pan()
		out = s.screen.inbound(out)
		if err != nil {
			if s.screen.lock == Unlocked {
				s.screen.lock = LockInput
			}
			s.keys, s.keyBytes = nil, 0
		}
		s.mu.Unlock()
		if err != nil {
			return nil
		} // Operator errors remain visible in the screen lock.
		if out != nil {
			if err := s.sendLocked([]byte{dataType, 0, 0}, out); err != nil {
				return err
			}
		}
	}
}
