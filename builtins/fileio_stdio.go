package builtins

import (
	"bytes"
	"errors"
	"io"
	"os"
	"sync/atomic"
	"syscall"
)

// stdioStream is a C stdio FILE as glibc 2.36 implements one for a file
// opened with fopen (libio/fileops.c and genops.c). Toast's FileIO builtins
// read and write through FILE (src/fileio.cc), so its buffering is
// observable: written bytes wait in the buffer, read-ahead hides later
// changes to the file, end of file is sticky, and a read error stops later
// getline calls. Each method below is the glibc function named in its
// comment, kept statement for statement so the same calls leave the same
// state. The fields are glibc's FILE fields; offsets into buf stand for its
// pointers (buf_base is 0, buf_end is len(buf)).
type stdioStream struct {
	file *os.File
	// Set for nonregular handles, whose OS reads may need interruption.
	closeState *atomic.Uint32
	buf        []byte // _IO_buf_base..._IO_buf_end; nil until allocated

	rbase, rptr, rend int // _IO_read_base, _IO_read_ptr, _IO_read_end
	wbase, wptr, wend int // _IO_write_base, _IO_write_ptr, _IO_write_end
	// writeSet is false while _IO_write_base is NULL: before anything set
	// the put pointers.
	writeSet bool

	offset int64 // _offset: the file descriptor's offset, stdioPosBad when unknown

	eof, err, putting          bool // _IO_EOF_SEEN, _IO_ERR_SEEN, _IO_CURRENTLY_PUTTING
	noReads, noWrites, appends bool // _IO_NO_READS, _IO_NO_WRITES, _IO_IS_APPENDING

	// errno is C's errno: the error of the last system call that failed.
	// Toast clears it at the start of each builtin.
	errno error
}

const (
	stdioBUFSIZ  = 8192 // BUFSIZ
	stdioPosBad  = -1   // _IO_pos_BAD
	stdioSeekSet = io.SeekStart
	stdioSeekCur = io.SeekCurrent
	stdioSeekEnd = io.SeekEnd
)

// newStdioStream is _IO_new_file_fopen and _IO_file_open for an opened file
// and Toast's mode letter ('r', 'w' or 'a') with or without '+'.
func newStdioStream(file *os.File, access byte, update bool) *stdioStream {
	s := &stdioStream{file: file, offset: stdioPosBad}
	switch access {
	case 'r':
		s.noWrites = true
	case 'w':
		s.noReads = true
	case 'a':
		s.noReads, s.appends = true, true
	}
	if update {
		s.noReads, s.noWrites = false, false
	}
	// "For append mode, send the file offset to the end of the file."
	if s.appends && s.noReads {
		if _, err := file.Seek(0, io.SeekEnd); err != nil && !errors.Is(err, syscall.ESPIPE) {
			s.errno = err
		}
	}
	return s
}

func (s *stdioStream) setg(base, ptr, end int) { s.rbase, s.rptr, s.rend = base, ptr, end }
func (s *stdioStream) setp(base, end int) {
	s.wbase, s.wptr, s.wend, s.writeSet = base, base, end, true
}

// doallocbuf is _IO_doallocbuf with _IO_file_doallocate: st_blksize bytes
// when 0 < st_blksize < BUFSIZ, else BUFSIZ.
func (s *stdioStream) doallocbuf() {
	if s.buf != nil {
		return
	}
	size := stdioBUFSIZ
	if st, err := s.file.Stat(); err == nil {
		if blksize := fileBlockSize(st); blksize > 0 && blksize < stdioBUFSIZ {
			size = int(blksize)
		}
	}
	s.buf = make([]byte, size)
}

// sysread is _IO_SYSREAD: read(2), returning -1 on an error.
func (s *stdioStream) sysread(p []byte) int {
	if s.closeState != nil {
		if !s.closeState.CompareAndSwap(fileReadIdle, fileReadActive) {
			s.errno = os.ErrClosed
			return -1
		}
		defer s.closeState.CompareAndSwap(fileReadActive, fileReadIdle)
	}
	n, err := s.file.Read(p)
	if n > 0 {
		return n
	}
	if err != nil && err != io.EOF {
		s.errno = err
		return -1
	}
	return 0
}

// sysseek is _IO_SYSSEEK: lseek(2).
func (s *stdioStream) sysseek(offset int64, whence int) (int64, bool) {
	pos, err := s.file.Seek(offset, whence)
	if err != nil {
		s.errno = err
		return 0, false
	}
	return pos, true
}

// syswrite is _IO_new_file_write: write(2) until done or an error.
func (s *stdioStream) syswrite(data []byte) int {
	n, err := s.file.Write(data)
	if err != nil {
		s.err = true
		s.errno = err
	}
	if s.offset >= 0 {
		s.offset += int64(n)
	}
	return n
}

// newDoWrite is new_do_write.
func (s *stdioStream) newDoWrite(data []byte) int {
	if s.appends {
		s.offset = stdioPosBad
	} else if s.rend != s.wbase {
		pos, ok := s.sysseek(int64(s.wbase-s.rend), stdioSeekCur)
		if !ok {
			return 0
		}
		s.offset = pos
	}
	count := s.syswrite(data)
	s.setg(0, 0, 0)
	s.setp(0, len(s.buf))
	return count
}

// doWrite is _IO_new_do_write.
func (s *stdioStream) doWrite(data []byte) bool {
	return len(data) == 0 || s.newDoWrite(data) == len(data)
}

// doFlush is _IO_do_flush.
func (s *stdioStream) doFlush() bool {
	return s.doWrite(s.buf[s.wbase:s.wptr])
}

// overflow is _IO_new_file_overflow; ch < 0 is EOF. It returns false for EOF.
func (s *stdioStream) overflow(ch int) bool {
	if s.noWrites {
		s.err = true
		s.errno = syscall.EBADF
		return false
	}
	if !s.putting || !s.writeSet {
		if !s.writeSet {
			s.doallocbuf()
			s.setg(0, 0, 0)
		}
		if s.rptr == len(s.buf) {
			s.rend, s.rptr = 0, 0
		}
		s.wptr = s.rptr
		s.wbase = s.wptr
		s.wend = len(s.buf)
		s.writeSet = true
		s.rbase, s.rptr = s.rend, s.rend
		s.putting = true
	}
	if ch < 0 {
		return s.doWrite(s.buf[s.wbase:s.wptr])
	}
	if s.wptr == len(s.buf) {
		if !s.doFlush() {
			return false
		}
	}
	s.buf[s.wptr] = byte(ch)
	s.wptr++
	return true
}

// switchToGetMode is _IO_switch_to_get_mode.
func (s *stdioStream) switchToGetMode() bool {
	if s.wptr > s.wbase {
		if !s.overflow(-1) {
			return false
		}
	}
	s.rbase = 0
	if s.wptr > s.rend {
		s.rend = s.wptr
	}
	s.rptr = s.wptr
	s.wbase, s.wptr, s.wend = s.rptr, s.rptr, s.rptr
	s.putting = false
	return true
}

// fileUnderflow is _IO_new_file_underflow. It returns false for EOF.
func (s *stdioStream) fileUnderflow() bool {
	if s.eof {
		return false
	}
	if s.noReads {
		s.err = true
		s.errno = syscall.EBADF
		return false
	}
	if s.rptr < s.rend {
		return true
	}
	s.doallocbuf()
	s.switchToGetMode()
	s.setg(0, 0, 0)
	s.setp(0, 0)
	count := s.sysread(s.buf)
	if count <= 0 {
		if count == 0 {
			s.eof = true
		} else {
			s.err = true
			count = 0
		}
	}
	s.rend += count
	if count == 0 {
		s.offset = stdioPosBad
		return false
	}
	if s.offset != stdioPosBad {
		s.offset += int64(count)
	}
	return true
}

// underflow is __underflow.
func (s *stdioStream) underflow() bool {
	if s.putting && !s.switchToGetMode() {
		return false
	}
	if s.rptr < s.rend {
		return true
	}
	return s.fileUnderflow()
}

// getline is __getdelim with '\n': it passes the line's bytes, the newline
// included, to take in buffer-sized pieces (valid only during the call) and
// returns false where getline returns -1.
func (s *stdioStream) getline(take func([]byte)) bool {
	if s.err {
		return false
	}
	n := s.rend - s.rptr
	if n <= 0 {
		if !s.underflow() {
			return false
		}
		n = s.rend - s.rptr
	}
	for {
		piece := s.buf[s.rptr : s.rptr+n]
		newline := bytes.IndexByte(piece, '\n')
		if newline >= 0 {
			piece = piece[:newline+1]
		}
		take(piece)
		s.rptr += len(piece)
		if newline >= 0 || !s.underflow() {
			break
		}
		n = s.rend - s.rptr
	}
	return true
}

// fread is _IO_fread with _IO_file_xsgetn: it returns the bytes read.
func (s *stdioStream) fread(p []byte) int {
	if len(p) == 0 {
		return 0
	}
	s.doallocbuf()
	want, got := len(p), 0
	for want > 0 {
		have := s.rend - s.rptr
		if want <= have {
			copy(p[got:], s.buf[s.rptr:s.rptr+want])
			s.rptr += want
			got += want
			want = 0
			continue
		}
		if have > 0 {
			copy(p[got:], s.buf[s.rptr:s.rend])
			got += have
			want -= have
			s.rptr += have
		}
		// "If we now want less than a buffer, underflow and repeat the copy.
		// Otherwise, _IO_SYSREAD directly to the user buffer."
		if want < len(s.buf) {
			if !s.underflow() {
				break
			}
			continue
		}
		s.setg(0, 0, 0)
		s.setp(0, 0)
		count := want
		if len(s.buf) >= 128 {
			count -= want % len(s.buf)
		}
		n := s.sysread(p[got : got+count])
		if n <= 0 {
			if n == 0 {
				s.eof = true
			} else {
				s.err = true
			}
			break
		}
		got += n
		want -= n
		if s.offset != stdioPosBad {
			s.offset += int64(n)
		}
	}
	return got
}

// defaultXsputn is _IO_default_xsputn.
func (s *stdioStream) defaultXsputn(data []byte) int {
	more := len(data)
	if more <= 0 {
		return 0
	}
	i := 0
	for {
		if s.wptr < s.wend {
			count := min(s.wend-s.wptr, more)
			copy(s.buf[s.wptr:], data[i:i+count])
			s.wptr += count
			i += count
			more -= count
		}
		if more == 0 {
			break
		}
		ch := data[i]
		i++
		if !s.overflow(int(ch)) {
			break
		}
		more--
	}
	return len(data) - more
}

// xsputn is _IO_new_file_xsputn for a fully buffered file; -1 is EOF.
func (s *stdioStream) xsputn(data []byte) int {
	n := len(data)
	if n <= 0 {
		return 0
	}
	toDo := n
	count := 0
	if s.wend > s.wptr {
		count = s.wend - s.wptr
	}
	if count > 0 {
		count = min(count, toDo)
		copy(s.buf[s.wptr:], data[:count])
		s.wptr += count
		data = data[count:]
		toDo -= count
	}
	if toDo > 0 {
		if !s.overflow(-1) {
			return n - toDo
		}
		blockSize := len(s.buf)
		doWrite := toDo
		if blockSize >= 128 {
			doWrite = toDo - toDo%blockSize
		}
		if doWrite > 0 {
			written := s.newDoWrite(data[:doWrite])
			toDo -= written
			if written < doWrite {
				return n - toDo
			}
		}
		if toDo > 0 {
			toDo -= s.defaultXsputn(data[doWrite:])
		}
	}
	return n - toDo
}

// fputs is _IO_fputs: the bytes up to the first NUL, as strlen sees them.
func (s *stdioStream) fputs(data []byte) bool {
	if nul := bytes.IndexByte(data, 0); nul >= 0 {
		data = data[:nul]
	}
	return s.xsputn(data) == len(data)
}

// fputc is putc.
func (s *stdioStream) fputc(ch byte) bool {
	if s.wptr >= s.wend {
		return s.overflow(int(ch))
	}
	s.buf[s.wptr] = ch
	s.wptr++
	return true
}

// fwrite is _IO_fwrite: the count written, all of it when xsputn could not
// flush the buffer the data now sits in.
func (s *stdioStream) fwrite(data []byte) int {
	if len(data) == 0 {
		return 0
	}
	written := s.xsputn(data)
	if written == len(data) || written == -1 {
		return len(data)
	}
	return written
}

// fflush is _IO_fflush with _IO_new_file_sync.
func (s *stdioStream) fflush() bool {
	if s.wptr > s.wbase {
		if !s.doFlush() {
			return false
		}
	}
	if delta := s.rptr - s.rend; delta != 0 {
		if _, ok := s.sysseek(int64(delta), stdioSeekCur); ok {
			s.rend = s.rptr
		} else if !errors.Is(s.errno, syscall.ESPIPE) {
			return false
		}
	}
	s.offset = stdioPosBad
	return true
}

// seekoff is _IO_new_file_seekoff for fseek (mode != 0). It returns false
// for EOF.
func (s *stdioStream) seekoff(offset int64, dir int) bool {
	mustBeExact := s.rbase == s.rend && s.wbase == s.wptr
	wasWriting := s.wptr > s.wbase || s.putting
	if wasWriting && !s.switchToGetMode() {
		return false
	}
	if s.buf == nil {
		s.doallocbuf()
		s.setp(0, 0)
		s.setg(0, 0, 0)
	}
	switch dir {
	case stdioSeekCur:
		offset -= int64(s.rend - s.rptr)
		if s.offset == stdioPosBad {
			return s.seekDumb(offset, dir)
		}
		offset += s.offset
		if offset < 0 {
			s.errno = syscall.EINVAL
			return false
		}
	case stdioSeekEnd:
		st, err := s.file.Stat()
		if err != nil || !st.Mode().IsRegular() {
			if err != nil {
				s.errno = err
			}
			return s.seekDumb(offset, dir)
		}
		offset += st.Size()
	}
	// "If destination is within current buffer, optimize."
	if s.offset != stdioPosBad {
		start := s.offset - int64(s.rend)
		if offset >= start && offset < s.offset {
			s.setg(0, int(offset-start), s.rend)
			s.setp(0, 0)
			s.eof = false
			// resync: the kernel offset may have changed behind our back.
			if s.offset >= 0 {
				s.sysseek(s.offset, stdioSeekSet)
			}
			return true
		}
	}
	if s.noReads {
		return s.seekDumb(offset, stdioSeekSet)
	}
	// "Try to seek to a block boundary."
	blockSize := int64(len(s.buf))
	newOffset := offset & ^(blockSize - 1)
	delta := offset - newOffset
	if delta > blockSize {
		newOffset, delta = offset, 0
	}
	result, ok := s.sysseek(newOffset, stdioSeekSet)
	if !ok {
		return false
	}
	count := 0
	if delta != 0 {
		want := len(s.buf)
		if mustBeExact {
			want = int(delta)
		}
		count = s.sysread(s.buf[:want])
		if int64(count) < delta {
			if count < 0 {
				return s.seekDumb(delta, stdioSeekCur)
			}
			return s.seekDumb(delta-int64(count), stdioSeekCur)
		}
	}
	s.setg(0, int(delta), count)
	s.setp(0, 0)
	s.offset = result + int64(count)
	s.eof = false
	return true
}

// seekDumb is _IO_new_file_seekoff's "dumb" path: a plain lseek that drops
// the buffer.
func (s *stdioStream) seekDumb(offset int64, dir int) bool {
	result, ok := s.sysseek(offset, dir)
	if ok {
		s.eof = false
		s.offset = result
		s.setg(0, 0, 0)
		s.setp(0, 0)
	}
	return ok
}

// ftell is ftell with do_ftell.
func (s *stdioStream) ftell() (int64, bool) {
	var adjust int64
	if s.buf != nil {
		unflushed := s.wptr > s.wbase
		if unflushed && s.appends {
			result, ok := s.sysseek(0, stdioSeekEnd)
			if !ok {
				return s.ftellFailed()
			}
			s.offset = result
		}
		switch {
		case !unflushed:
			adjust -= int64(s.rend - s.rptr)
		case s.appends:
			adjust += int64(s.wptr - s.wbase)
		default:
			adjust += int64(s.wptr - s.rend)
		}
	}
	result := s.offset
	if result == stdioPosBad {
		pos, ok := s.sysseek(0, stdioSeekCur)
		if !ok {
			return s.ftellFailed()
		}
		result = pos
	}
	result += adjust
	if result < 0 {
		s.errno = syscall.EINVAL
		return s.ftellFailed()
	}
	return result, true
}

// ftellFailed is ftell's "if (errno == 0) __set_errno (EIO)".
func (s *stdioStream) ftellFailed() (int64, bool) {
	if s.errno == nil {
		s.errno = syscall.EIO
	}
	return -1, false
}

// rewind is rewind: seek to the start, ignoring errors, and clear both
// indicators.
func (s *stdioStream) rewind() {
	s.seekoff(0, stdioSeekSet)
	s.eof, s.err = false, false
}

// close is fclose with _IO_new_file_close_it: write what is pending, then
// close the descriptor.
func (s *stdioStream) close() error {
	var writeErr error
	if !s.noWrites && s.putting && !s.doFlush() {
		writeErr = s.errno
	}
	if err := s.file.Close(); err != nil {
		return err
	}
	return writeErr
}
