package compressvfs

type initialScanFile struct {
	physical
	durableEnd *int64
	start      int64
	window     []byte
}

const initialScanWindow = 64 * 1024

func (f *initialScanFile) size() (int64, error) {

	f.window = f.window[:0]
	return f.physical.size()
}

func (f *initialScanFile) read(p []byte, offset int64) error {
	length := int64(len(p))
	bound := *f.durableEnd
	if length == 0 || offset < headerSize || offset >= bound || length > bound-offset || length > initialScanWindow {
		return f.physical.read(p, offset)
	}
	position := offset - f.start
	if position >= 0 && position <= int64(len(f.window))-length {
		copy(p, f.window[position:position+length])
		return nil
	}

	width := min(int64(initialScanWindow), bound-offset)
	if int64(cap(f.window)) < width {
		f.window = make([]byte, width)
	} else {
		f.window = f.window[:width]
	}
	if err := f.physical.read(f.window, offset); err != nil {
		f.window = f.window[:0]
		if width == length {
			return err
		}

		return f.physical.read(p, offset)
	}
	f.start = offset
	copy(p, f.window[:length])
	return nil
}
