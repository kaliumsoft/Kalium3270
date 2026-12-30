package kalium3270

import (
	"encoding/binary"
	"slices"
)

const (
	sfWindow      = 0x0b
	sfCreate      = 0x0c
	sfDestroy     = 0x0d
	sfActivate    = 0x0e
	maxPartitions = 16
)

// A viewport maps a rectangle of the presentation space onto the display.
type viewport struct {
	top, left, rows, cols, row, col int
}

func (s *Session) partition(id byte) *screen {
	if s.parts == nil {
		if id == 0 {
			return s.screen
		}
		return nil
	}
	return s.parts[id]
}

// PartitionSnapshot returns the complete presentation space for a partition.
func (s *Session) PartitionSnapshot(id byte) (Screen, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.partition(id)
	if p == nil {
		return Screen{}, ErrRange
	}
	return p.snapshot(), nil
}

func (s *Session) visible() Screen {
	if s.parts == nil {
		return s.screen.snapshot()
	}
	out := s.screen.snapshot()
	out.Rows, out.Cols = s.screen.maxRows, s.screen.maxCols
	out.Cells = make([]Cell, out.Rows*out.Cols)
	for i := range out.Cells {
		out.Cells[i].Rune = ' '
	}
	for _, p := range s.parts {
		v := p.view
		sc := p.snapshot()
		for i := range v.rows {
			from := (v.row+i)*sc.Cols + v.col
			to := (v.top+i)*out.Cols + v.left
			line := out.Cells[to : to+v.cols]
			copy(line, sc.Cells[from:from+v.cols])
			if line[0].DBCS == DBCSTrail {
				line[0].DBCS = SingleByte
				line[0].Rune = ' '
			}
			if last := &line[len(line)-1]; last.DBCS == DBCSLead {
				last.DBCS = SingleByte
				last.Rune = ' '
			}
		}
	}
	v := s.screen.view
	out.Cursor = (v.top+out.Cursor/s.screen.cols-v.row)*out.Cols + v.left + out.Cursor%s.screen.cols - v.col
	return out
}

func (s *Session) implicit() {
	if s.parts == nil {
		return
	}
	s.discardQueuedInput()
	p := s.screen
	s.parts = nil
	s.screen = &screen{maxRows: p.maxRows, maxCols: p.maxCols, defaultRows: p.baseRows, defaultCols: p.baseCols, altRows: p.baseAltRows, altCols: p.baseAltCols, cp: p.cp, page: p.page, nullSpace: p.nullSpace, lock: LockSystem, aid: aidNone}
	s.screen.erase(false)
}

func (s *Session) createPartition(b []byte) error {
	if len(b) == 0 || len(b) > 27 || b[0] > 126 || len(b) > 3 && len(b)%2 == 0 {
		return errData
	}
	if len(b) > 1 && b[1] > 2 || len(b) > 2 && b[2]&0xbf != 0 {
		return errData
	}
	base := s.screen
	dr, dc, ar, ac := base.defaultRows, base.defaultCols, base.altRows, base.altCols
	if s.parts != nil {
		dr, dc, ar, ac = base.baseRows, base.baseCols, base.baseAltRows, base.baseAltCols
	}
	num := func(off, def int) int {
		if len(b) < off+2 {
			return def
		}
		return int(binary.BigEndian.Uint16(b[off:]))
	}
	h, w := num(3, dr), num(5, dc)
	if h < 1 || w < 1 || h > 16383/w || base.page != nil && w%2 != 0 {
		return errData
	}
	v := viewport{num(7, 0), num(9, 0), num(11, min(h, base.maxRows)), num(13, min(w, base.maxCols)), num(15, 0), num(17, 0)}
	if v.rows < 1 || v.cols < 1 || v.top+v.rows > base.maxRows || v.left+v.cols > base.maxCols || v.row+v.rows > h || v.col+v.cols > w {
		return errData
	}
	if err := s.checkViewport(b[0], h, w, v); err != nil {
		return err
	}
	p := &screen{maxRows: base.maxRows, maxCols: base.maxCols, baseRows: dr, baseCols: dc, baseAltRows: ar, baseAltCols: ac, defaultRows: h, defaultCols: w, altRows: h, altCols: w, cp: base.cp, page: base.page, nullSpace: base.nullSpace, aid: aidNone, view: v, pid: b[0], explicit: true}
	p.erase(false)
	p.cursor = v.row*w + v.col
	if s.parts == nil {
		s.parts = make(map[byte]*screen)
	}
	s.parts[p.pid] = p
	if len(s.parts) == 1 || base.pid == p.pid {
		s.screen = p
		s.discardQueuedInput()
	}
	return nil
}

func (p *screen) pan() {
	if !p.explicit {
		return
	}
	v := &p.view
	r, c := p.cursor/p.cols, p.cursor%p.cols
	v.row = max(r-v.rows+1, min(v.row, r))
	v.col = max(c-v.cols+1, min(v.col, c))
}

func (p *screen) inbound(data []byte) []byte {
	if !p.explicit || len(data) == 0 {
		return data
	}
	// A zero structured field length extends to the end of the record.
	n := len(data) + 4
	if n > 65535 {
		n = 0
	}
	out := binary.BigEndian.AppendUint16([]byte{aidSF}, uint16(n))
	return append(append(out, 0x80, p.pid), data...)
}

func (s *Session) routeSF(sf []byte) ([]byte, error) {
	if len(sf) < 3 {
		return nil, errData
	}
	id, b := sf[2], sf[3:]
	if id == 0x0f && len(b) > 0 && b[0] == 0x0a {
		return nil, s.modifyPartition(b)
	}
	if id == sfEraseReset {
		if len(b) != 1 {
			return nil, errData
		}
		s.implicit()
		return s.screen.structuredFields(sf)
	}
	if id == sfCreate && (s.transfer != nil || s.screen.nvt || s.screen.sscp) {
		return nil, errData
	}
	if id == sfCreate {
		return nil, s.createPartition(b)
	}
	if len(b) == 0 {
		return nil, errData
	}
	pid := b[0]
	if id == sfReadPartition && len(b) >= 2 && (b[1] == 2 || b[1] == 3) {
		return s.screen.structuredFields(sf)
	}
	p := s.partition(pid)
	switch id {
	case sfActivate, sfDestroy, sfWindow, sfOutbound3270, sfReadPartition, sfSetReplyMode:
		if p == nil {
			return nil, errData
		}
	default:
		return s.screen.structuredFields(sf)
	}
	switch id {
	case sfActivate:
		if len(b) != 1 || !p.explicit {
			return nil, errData
		}
		s.screen = p
		s.discardQueuedInput()
	case sfDestroy:
		if len(b) != 1 || !p.explicit {
			return nil, errData
		}
		delete(s.parts, pid)
		if len(s.parts) == 0 {
			s.implicit()
		} else if s.screen == p {
			s.discardQueuedInput()
			for n := 1; n <= 127; n++ {
				if next := s.parts[byte((int(pid)+n)%127)]; next != nil {
					s.screen = next
					break
				}
			}
		}
	case sfWindow:
		if len(b) != 5 || !p.explicit {
			return nil, errData
		}
		r, c := int(binary.BigEndian.Uint16(b[1:])), int(binary.BigEndian.Uint16(b[3:]))
		v := &p.view
		if r+v.rows > p.rows || c+v.cols > p.cols {
			return nil, errData
		}
		v.row, v.col = r, c
		p.clampWindow()
	case sfReadPartition:
		if len(b) != 2 {
			return nil, errData
		}
		old := p.aid
		p.aid = 0x61
		reply, err := p.structuredFields(sf)
		p.aid = old
		return p.inbound(reply), err
	case sfOutbound3270:
		if len(b) < 2 || !slices.Contains([]byte{cmdW, cmdEW, cmdEWA, cmdEAU, cmdWLocal, cmdEWLocal, cmdEWALocal, cmdEAULocal}, b[1]) {
			return nil, errData
		}
		out, err := p.apply(b[1:])
		p.pan()
		return out, err
	default:
		return p.structuredFields(sf)
	}
	return nil, nil
}

func (s *Session) checkViewport(pid byte, h, w int, v viewport) error {
	total := h * w
	for id, p := range s.parts {
		if id == pid {
			continue
		}
		total += len(p.buf)
		a := p.view
		if v.top < a.top+a.rows && a.top < v.top+v.rows && v.left < a.left+a.cols && a.left < v.left+v.cols {
			return errData
		}
	}
	if total > 16383 || len(s.parts) >= maxPartitions && s.parts[pid] == nil {
		return errData
	}

	return nil
}

// Modify Partition changes the viewport without erasing its presentation space.
func (s *Session) modifyPartition(b []byte) error {
	if len(b) < 3 || len(b) > 29 || len(b)%2 != 1 || b[1] != 0 {
		return errData
	}
	p := s.partition(b[2])
	if p == nil || !p.explicit {
		return errData
	}
	v := p.view
	for i, target := range []*int{&v.top, &v.left, &v.rows, &v.cols, &v.row, &v.col} {
		off := 9 + i*2
		if off+2 <= len(b) {
			*target = int(binary.BigEndian.Uint16(b[off:]))
		}
	}
	if v.rows < 1 || v.cols < 1 || v.top+v.rows > p.maxRows || v.left+v.cols > p.maxCols || v.row+v.rows > p.rows || v.col+v.cols > p.cols {
		return errData
	}
	if err := s.checkViewport(p.pid, p.rows, p.cols, v); err != nil {
		return err
	}
	p.view = v
	p.clampWindow()
	return nil
}

func (p *screen) clampWindow() {
	v := p.view
	r, c := p.cursor/p.cols, p.cursor%p.cols
	p.cursor = max(v.row, min(r, v.row+v.rows-1))*p.cols + max(v.col, min(c, v.col+v.cols-1))
}
