package kalium3270

// validSize fits the 3270 14-bit address space without overflowing an int.
func validSize(rows, cols int) bool {
	return rows >= 24 && cols >= 80 && rows <= 16383/cols
}

func (s *screen) bind(data []byte) error {
	if len(data) < 25 || data[0] != 0x31 {
		return errData
	}
	dr, dc, ar, ac := 24, 80, s.maxRows, s.maxCols
	switch data[24] {
	case 0x00, 0x02:
		ar, ac = 24, 80
	case 0x03:
	case 0x7e:
		dr, dc = int(data[20]), int(data[21])
		ar, ac = dr, dc
	case 0x7f:
		dr, dc, ar, ac = int(data[20]), int(data[21]), int(data[22]), int(data[23])
	default:
		return errData
	}
	if !validSize(dr, dc) || !validSize(ar, ac) || dr > s.maxRows || ar > s.maxRows || dc > s.maxCols || ac > s.maxCols {
		return errData
	}
	s.defaultRows, s.defaultCols, s.altRows, s.altCols = dr, dc, ar, ac
	s.erase(false)
	s.lock = LockSystem
	return nil
}
