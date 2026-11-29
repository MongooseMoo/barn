package builtins

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"

	"github.com/MongooseMoo/barn/types"
)

type mooFileHandle struct {
	// Serialize position-changing operations, including a chunk read and its rewind.
	// Close deliberately bypasses this lock so it can interrupt blocked pipe reads.
	positionMu sync.Mutex
	regular    bool
	id         int64
	// file is nil while file_open holds the number for a file it is opening.
	file *os.File
	// name is the name given to file_open, which Toast's file_name and
	// errors return (src/fileio.cc:145).
	name   string
	mode   string
	binary bool
	// eof and failed are the stdio end-of-file and error indicators Toast's
	// reads go through, guarded by positionMu: a read that reaches the end
	// sets eof, and only a seek or rewind clears it; a read that fails sets
	// failed, and only a rewind clears it.
	eof    bool
	failed bool
}

func (h *mooFileHandle) canRead() bool {
	if len(h.mode) < 2 {
		return false
	}
	if h.mode[1] == '+' {
		return true // read-write mode
	}
	return h.mode[0] == 'r'
}

func (h *mooFileHandle) canWrite() bool {
	if len(h.mode) < 2 {
		return false
	}
	if h.mode[1] == '+' {
		return true // read-write mode
	}
	return h.mode[0] == 'w' || h.mode[0] == 'a'
}

// ensureFilesRoot creates files/ for sqlite_open. The FileIO builtins never
// create it, as Toast's do not.
func ensureFilesRoot() error {
	return os.MkdirAll("files", 0o755)
}

func sanitizeFilePath(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", fmt.Errorf("empty path")
	}
	// Toast's file_resolve_path strips a leading "/" rather than rejecting it,
	// rooting the path inside files/ (so "/tmp/foo" → "files/tmp/foo").
	if len(path) > 0 && path[0] == '/' {
		path = path[1:]
	}
	// Toast's file_verify_path uses Unix semantics: only "/" separates path
	// components and a backslash is an ordinary filename character. Reject the
	// same forward-slash traversal patterns Toast rejects, but treat backslash
	// literally (so "foo\..\bar" is a plain — and almost certainly missing —
	// filename, yielding E_FILE rather than a traversal rejection).
	// Reject if it starts with "..".
	if len(path) > 1 && path[0] == '.' && path[1] == '.' {
		return "", fmt.Errorf("path traversal disallowed")
	}
	// Reject if it contains "/." anywhere (catches "../", "./", and hidden
	// files like ".hidden").
	if strings.Contains(path, "/.") {
		return "", fmt.Errorf("path traversal disallowed")
	}
	clean := filepath.Clean(path)
	// Defense in depth on platforms where "\" is also a path separator
	// (Windows): ensure the resolved path cannot escape the files/ root even
	// though we no longer reject backslashes outright.
	root, err := filepath.Abs("files")
	if err != nil {
		return "", err
	}
	full, err := filepath.Abs(resolveFilePath(clean))
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, full)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes files root")
	}
	return clean, nil
}

func resolveFilePath(rel string) string {
	return filepath.Join("files", rel)
}

// fileIOPath applies Toast's file_verify_path to a FileIO pathname
// (src/fileio.cc:278-294): a name starting with ".." or containing "/." is
// refused; anything else, the empty name included, names something below
// files/. It returns the path for os.Root, "." for files/ itself. Leading
// slashes are dropped, as file_resolve_path does with one ("files//x" is
// "files/x"); a trailing slash is kept so the kernel sees it as Toast's does.
func fileIOPath(name string) (string, bool) {
	if len(name) > 1 && name[0] == '.' && name[1] == '.' || strings.Contains(name, "/.") {
		return "", false
	}
	path := strings.TrimLeft(name, "/")
	if path == "" {
		return ".", true
	}
	// Where "\" also separates components (Windows), the checks above do not
	// see a "..\" component; os.Root refuses an escape, but reject it here so
	// the refusal is the same as for "../".
	root, err := filepath.Abs("files")
	if err != nil {
		return "", false
	}
	full, err := filepath.Abs(resolveFilePath(filepath.Clean(path)))
	if err != nil {
		return "", false
	}
	if rel, err := filepath.Rel(root, full); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return path, true
}

// fileRaise is make_raise_pack: an error with Toast's message and value.
func fileRaise(code types.ErrorCode, message string, value types.Value) types.Result {
	return types.Raise(types.NewErr(code), message, value)
}

// fileRaiseErrno is Toast's file_raise_errno (src/fileio.cc:245-255): E_FILE
// with strerror(errno) as the message and value as the value. A nil or io.EOF
// err stands for errno 0, which Toast reports as "End of file" with the value
// "End of file".
func fileRaiseErrno(err error, value string) types.Result {
	if err == nil || errors.Is(err, io.EOF) {
		return fileRaise(types.E_FILE, "End of file", types.NewStr("End of file"))
	}
	return fileRaise(types.E_FILE, fileStrerror(err), types.NewStr(value))
}

// fileStrerror is the strerror text for the errno inside err. An error with
// no errno (an os.Root refusal) keeps Go's text.
func fileStrerror(err error) string {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return errnoStrerror(errno)
	}
	return err.Error()
}

// fileInvalidPathname is file_raise_notokfilename.
func fileInvalidPathname(name string) types.Result {
	return fileRaise(types.E_INVARG, "Invalid pathname", types.NewStr(name))
}

// fileInvalidHandle is the "Invalid FHANDLE" raise every handle builtin makes.
func fileInvalidHandle(v types.Value) types.Result {
	return fileRaise(types.E_INVARG, "Invalid FHANDLE", v)
}

func parseFileOpenMode(mode string) (int, bool, error) {
	// Toast requires exactly 4 characters: [rwa][+-][tb][fn]
	if len(mode) != 4 {
		return 0, false, fmt.Errorf("invalid mode: must be exactly 4 characters")
	}
	// Position 0: r/w/a
	flags := 0
	switch mode[0] {
	case 'r':
		flags = os.O_RDONLY
	case 'w':
		flags = os.O_CREATE | os.O_TRUNC | os.O_WRONLY
	case 'a':
		flags = os.O_CREATE | os.O_APPEND | os.O_WRONLY
	default:
		return 0, false, fmt.Errorf("invalid mode: first char must be r/w/a")
	}
	// Position 1: + or -
	switch mode[1] {
	case '+':
		switch mode[0] {
		case 'r':
			flags = os.O_RDWR
		case 'w':
			flags = os.O_CREATE | os.O_TRUNC | os.O_RDWR
		default:
			flags = os.O_CREATE | os.O_APPEND | os.O_RDWR
		}
	case '-':
		// no change
	default:
		return 0, false, fmt.Errorf("invalid mode: second char must be + or -")
	}
	// Position 2: t or b
	binary := false
	switch mode[2] {
	case 't':
		// text mode
	case 'b':
		binary = true
	default:
		return 0, false, fmt.Errorf("invalid mode: third char must be t or b")
	}
	// Position 3: f or n
	switch mode[3] {
	case 'f', 'n':
		// flush or no-flush
	default:
		return 0, false, fmt.Errorf("invalid mode: fourth char must be f or n")
	}
	return flags, binary, nil
}

// getFileHandle returns the open file v names, or Toast's "Invalid FHANDLE"
// error (file_handle_valid, src/fileio.cc:82-95) when v names none.
func getFileHandle(ctx *Execution, v types.Value) (*mooFileHandle, types.Result, bool) {
	if v.Type() != types.TYPE_INT {
		return nil, fileInvalidHandle(v), false
	}
	ctx.Session.runtime.files.mu.Lock()
	defer ctx.Session.runtime.files.mu.Unlock()
	handle := ctx.Session.runtime.files.handles[v.Int()]
	if handle == nil || handle.file == nil {
		return nil, fileInvalidHandle(v), false
	}
	return handle, types.Result{}, true
}

// defaultFileIOMaxFiles is Toast's FILE_IO_MAX_FILES (options.h).
const defaultFileIOMaxFiles = 256

// reserveFileHandle numbers a file being opened as Toast's file_handle_new
// does (src/fileio.cc:125-151): the lowest unused number at or above the next
// one, refused once $server_options.file_io_max_files files are open. The
// number stays reserved until the open finishes or releaseFileHandle frees it.
func reserveFileHandle(ctx *Execution) (int64, bool) {
	limit := int(serverIntOption(ctx, "file_io_max_files", defaultFileIOMaxFiles))
	files := &ctx.Session.runtime.files
	files.mu.Lock()
	defer files.mu.Unlock()
	for files.handles[files.nextID] != nil {
		files.nextID++
	}
	if len(files.handles) >= limit {
		return 0, false
	}
	id := files.nextID
	files.handles[id] = &mooFileHandle{id: id}
	files.nextID++
	return id, true
}

// releaseFileHandle frees a handle number; numbering starts again at 1 once no
// file is open (file_handle_destroy, src/fileio.cc:117-123).
func releaseFileHandle(ctx *Execution, id int64) {
	files := &ctx.Session.runtime.files
	files.mu.Lock()
	defer files.mu.Unlock()
	delete(files.handles, id)
	if len(files.handles) == 0 {
		files.nextID = 1
	}
}

// filterTextMode keeps printable ASCII bytes, matching the MOO text mode filter.
func filterTextMode(data []byte) string {
	var output strings.Builder
	appendFileText(&output, data, false, -1)
	return output.String()
}

func builtinFileOpen(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard {
		return types.Err(types.E_PERM)
	}
	if len(args) != 2 {
		return types.Err(types.E_ARGS)
	}
	if args[0].Type() != types.TYPE_STR || args[1].Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}
	name := args[0].Str()
	mode := args[1]
	path, ok := fileIOPath(name)
	if !ok {
		return fileInvalidPathname(name)
	}
	flags, binary, err := parseFileOpenMode(mode.Str())
	if err != nil {
		return fileRaise(types.E_INVARG, "Invalid mode string", mode)
	}
	id, ok := reserveFileHandle(ctx)
	if !ok {
		return fileRaise(types.E_QUOTA, "Too many files open", types.NewInt(0))
	}
	f, err := openInFilesRoot(path, flags)
	if err != nil {
		releaseFileHandle(ctx, id)
		return fileRaiseErrno(err, "file_open")
	}
	info, statErr := f.Stat()
	regular := statErr == nil && info.Mode().IsRegular()
	ctx.Session.runtime.files.mu.Lock()
	ctx.Session.runtime.files.handles[id] = &mooFileHandle{id: id, file: f, name: name, mode: mode.Str(), binary: binary, regular: regular}
	ctx.Session.runtime.files.mu.Unlock()
	return types.Ok(types.NewInt(id))
}

// openInFilesRoot opens path below files/. Like Toast's fopen of
// "files/<path>" it fails with ENOENT when files/ itself is missing.
func openInFilesRoot(path string, flags int) (*os.File, error) {
	root, err := os.OpenRoot("files")
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return root.OpenFile(path, flags, 0o666)
}

func builtinFileClose(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard {
		return types.Err(types.E_PERM)
	}
	if len(args) != 1 {
		return types.Err(types.E_ARGS)
	}
	h, invalid, ok := getFileHandle(ctx, args[0])
	if !ok {
		return invalid
	}
	_ = h.file.Close()
	releaseFileHandle(ctx, h.id)
	return types.Ok(types.NewInt(0))
}

func builtinFileName(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard {
		return types.Err(types.E_PERM)
	}
	if len(args) != 1 {
		return types.Err(types.E_ARGS)
	}
	h, invalid, ok := getFileHandle(ctx, args[0])
	if !ok {
		return invalid
	}
	return types.Ok(types.NewStr(h.name))
}

func builtinFileOpenmode(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard {
		return types.Err(types.E_PERM)
	}
	if len(args) != 1 {
		return types.Err(types.E_ARGS)
	}
	h, invalid, ok := getFileHandle(ctx, args[0])
	if !ok {
		return invalid
	}
	// Toast rebuilds the string from the mode bits (src/fileio.cc:438-482):
	// 'r' when readable, else 'w'; the second character is always '+'.
	openmode := []byte("w+tn")
	if h.canRead() {
		openmode[0] = 'r'
	}
	if h.binary {
		openmode[2] = 'b'
	}
	if h.mode[3] == 'f' {
		openmode[3] = 'f'
	}
	return types.Ok(types.NewStr(string(openmode)))
}

// fileReadBufferLength is Toast's FILE_IO_BUFFER_LENGTH: file_read asks stdio
// for at most this much at a time, and glibc reads a request this large
// straight from the file even after end of file (src/fileio.cc:772-789).
const fileReadBufferLength = 4096

func builtinFileRead(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard {
		return types.Err(types.E_PERM)
	}
	if len(args) != 2 {
		return types.Err(types.E_ARGS)
	}
	h, invalid, ok := getFileHandle(ctx, args[0])
	if !ok {
		return invalid
	}
	if !h.canRead() {
		return fileRaise(types.E_INVARG, "File is open write-only", args[0])
	}
	if args[1].Type() != types.TYPE_INT {
		return types.Err(types.E_TYPE)
	}
	n := args[1].Int()
	if n <= 0 {
		return fileRaise(types.E_INVARG, "Record length must be positive", args[1])
	}
	h.positionMu.Lock()
	defer h.positionMu.Unlock()
	if h.eof && n < fileReadBufferLength {
		// stdio's end-of-file indicator is sticky: a small read after end of
		// file reads nothing until a seek clears it.
		return fileRaiseErrno(nil, h.name)
	}
	limit := fileStringLimit(ctx)
	reachesEnd := false
	if h.regular {
		position, err := h.file.Seek(0, io.SeekCurrent)
		if err != nil {
			return fileRaiseErrno(err, h.name)
		}
		info, err := h.file.Stat()
		if err != nil {
			return fileRaiseErrno(err, h.name)
		}
		available := max(0, info.Size()-position)
		// fread asks for more than the file holds, reaching end of file.
		reachesEnd = n > available
		n = min(n, available)
	} else if limit > 0 {
		// Read once, as for a regular file. Allow a short stream read even
		// when the requested count exceeds the quota.
		n = min(n, int64(limit)+1)
	}
	// file_read returns a MOO string, so reject an actual result that cannot fit
	// the task's configured string limit before converting its size to int or
	// allocating the read buffer.
	if n > int64(^uint(0)>>1) || h.regular && limit > 0 && n > int64(limit) {
		return types.Err(types.E_QUOTA)
	}
	buf, pooled, pool := borrowFileReadBuffer(int(n))
	if pool != nil {
		defer pool.Put(pooled)
	}
	count := 0
	var err error
	if n > 0 {
		count, err = h.file.Read(buf)
	}
	if err != nil && err != io.EOF {
		h.failed = true
		if count == 0 {
			return fileRaiseErrno(err, h.name)
		}
	}
	if reachesEnd || err == io.EOF {
		h.eof = true
	}
	if count == 0 {
		// Nothing read: errno is 0, Toast's "End of file".
		return fileRaiseErrno(nil, h.name)
	}
	if !h.binary && h.regular {
		return types.Ok(types.NewStr(filterTextMode(buf[:count])))
	}
	var output strings.Builder
	if !appendFileText(&output, buf[:count], h.binary, limit) {
		return types.Err(types.E_QUOTA)
	}
	return types.Ok(types.NewStr(output.String()))
}

func fileStringLimit(ctx *Execution) int {
	limit := ctx.Session.maxStringConcatFor(ctx.Context)
	if limit <= 0 {
		return -1
	}
	return limit
}

func fileListStringLimit(limit, listLimit, listSize int, emptyEntry types.Value) int {
	if listLimit <= 0 {
		return limit
	}
	remaining := max(0, listLimit-listSize-types.ValueBytes(emptyEntry))
	if limit < 0 {
		return remaining
	}
	return min(limit, remaining)
}

func appendFileText(output *strings.Builder, data []byte, binary bool, limit int) bool {
	for _, b := range data {
		printable := b >= ' ' && b <= '~'
		size := 1
		if !printable || binary && b == '~' {
			if !binary {
				continue
			}
			size = 3
		}
		if limit >= 0 && size > limit-output.Len() {
			return false
		}
		if binary {
			encodeByte(output, b)
		} else {
			output.WriteByte(b)
		}
	}
	return true
}

// Pool only bounded buffers. The strings returned by both conversion paths own
// their storage, so the read buffer can be returned after conversion finishes.
var fileReadBufferPools [11]sync.Pool

func borrowFileReadBuffer(n int) ([]byte, *[]byte, *sync.Pool) {
	size, class := 64, 0
	for size < n && class < len(fileReadBufferPools)-1 {
		size *= 2
		class++
	}
	if n == 0 || n > size {
		return make([]byte, n), nil, nil
	}
	pool := &fileReadBufferPools[class]
	if buf, ok := pool.Get().(*[]byte); ok {
		return (*buf)[:n], buf, pool
	}
	buf := make([]byte, size)
	return buf[:n], &buf, pool
}

func builtinFileReadline(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard {
		return types.Err(types.E_PERM)
	}
	if len(args) != 1 {
		return types.Err(types.E_ARGS)
	}
	h, invalid, ok := getFileHandle(ctx, args[0])
	if !ok {
		return invalid
	}
	if !h.canRead() {
		return fileRaise(types.E_INVARG, "File is open write-only", args[0])
	}
	h.positionMu.Lock()
	defer h.positionMu.Unlock()
	if h.eof || h.failed {
		// getline on a stream whose end-of-file or error indicator is set
		// fails without reading and without setting errno.
		return fileRaiseErrno(nil, "readline")
	}
	var output strings.Builder
	limit := fileStringLimit(ctx)
	consumed := 0
	quotaExceeded := false
	var first [1]byte
	tmp := first[:]
	var pooled *[]byte
	var pool *sync.Pool
	defer func() {
		if pool != nil {
			pool.Put(pooled)
		}
	}()
	for {
		n, err := h.file.Read(tmp)
		if n > 0 {
			data := tmp[:n]
			newline := bytes.IndexByte(data, '\n')
			if newline >= 0 {
				data = data[:newline+1]
				// No unread bytes survive a call: reads, writes and external changes
				// continue at the consumed position, without a stale read-ahead cache.
				if unread := n - newline - 1; unread > 0 {
					if _, seekErr := h.file.Seek(-int64(unread), io.SeekCurrent); seekErr != nil {
						h.failed = true
						return fileRaiseErrno(seekErr, "readline")
					}
				}
			}
			consumed += len(data)
			if !quotaExceeded {
				quotaExceeded = !appendFileText(&output, data, h.binary, limit)
			}
			if newline >= 0 {
				break
			}
		}
		if err == io.EOF {
			h.eof = true
			break
		}
		if err != nil {
			h.failed = true
			return fileRaiseErrno(err, "readline")
		}
		// Keep one-byte reads for special/nonseekable files. Two initial byte
		// probes avoid borrowing a chunk or rewinding for empty and
		// one-character lines.
		if h.regular && pool == nil && consumed >= 2 {
			tmp, pooled, pool = borrowFileReadBuffer(4096)
		}
	}
	if consumed == 0 {
		return fileRaiseErrno(nil, "readline")
	}
	if quotaExceeded {
		return types.Err(types.E_QUOTA)
	}
	return types.Ok(types.NewStr(output.String()))
}

// builtinFileReadlines is Toast's file_readlines (src/fileio.cc:580-671): it
// rewinds, skips to line start, collects lines up to end and leaves the file
// at the start line. Running out of lines before the start line raises
// "End of file" and leaves the file at its end.
func builtinFileReadlines(ctx *Execution, args []types.Value) types.Result {
	if len(args) != 3 {
		return types.Err(types.E_ARGS)
	}
	if args[1].Type() != types.TYPE_INT || args[2].Type() != types.TYPE_INT {
		return types.Err(types.E_TYPE)
	}
	start := args[1].Int()
	end := args[2].Int()
	// Toast checks the range before the caller and the handle.
	if start < 1 || start > end {
		return types.Err(types.E_INVARG)
	}
	if !ctx.IsWizard {
		return types.Err(types.E_PERM)
	}
	h, invalid, ok := getFileHandle(ctx, args[0])
	if !ok {
		return invalid
	}
	if !h.canRead() {
		return fileRaise(types.E_INVARG, "File is open write-only", args[0])
	}
	h.positionMu.Lock()
	defer h.positionMu.Unlock()
	// rewind() clears both stdio indicators.
	h.eof, h.failed = false, false
	if _, err := h.file.Seek(0, io.SeekStart); err != nil {
		return fileRaiseErrno(err, "read_line")
	}
	// Read line-by-line keeping the trailing '\n' (getline semantics), then
	// apply the handle's mode-dependent filter exactly like file_read /
	// file_readline do. Toast applies the file_type in_filter to the raw
	// getline() output (newline included): binary mode ~XX-encodes
	// non-printable bytes (incl. '\n' -> "~0A"), text mode drops them.
	// See ToastStunt src/fileio.cc bf_file_readlines (in_filter on line,len)
	// and src/utils.cc raw_bytes_to_binary / raw_bytes_to_clean.
	reader := bufio.NewReader(h.file)
	out := make([]types.Value, 0)
	listLimit := ctx.Session.ListValueLimitForTask(ctx.Context)
	listSize := types.ListBytes(nil)
	stringLimit := fileStringLimit(ctx)
	consumed := int64(0)
	beginAt := int64(-1)
	var readErr error
	for lineNo := int64(0); lineNo < end; lineNo++ {
		if lineNo == start-1 {
			beginAt = consumed
		}
		var output strings.Builder
		hasLine := false
		limit := fileListStringLimit(stringLimit, listLimit, listSize, types.NewStr(""))
		var err error
		for {
			var fragment []byte
			fragment, err = reader.ReadSlice('\n')
			hasLine = hasLine || len(fragment) > 0
			consumed += int64(len(fragment))
			if lineNo >= start-1 && !appendFileText(&output, fragment, h.binary, limit) {
				_, _ = h.file.Seek(beginAt, io.SeekStart)
				return types.Err(types.E_QUOTA)
			}
			if err != bufio.ErrBufferFull {
				break
			}
		}
		if err != nil && err != io.EOF || !hasLine {
			// getline returned -1: end of file, or a read error.
			readErr = err
			break
		}
		if lineNo >= start-1 {
			value := types.NewStr(output.String())
			listSize += types.ValueBytes(value)
			if listLimit > 0 && listSize > listLimit {
				_, _ = h.file.Seek(beginAt, io.SeekStart)
				return types.Err(types.E_QUOTA)
			}
			out = append(out, value)
		}
	}
	if readErr != nil && readErr != io.EOF {
		h.failed = true
	}
	if beginAt < 0 {
		// The file ran out before the start line.
		h.eof = readErr == io.EOF
		if _, err := h.file.Seek(consumed, io.SeekStart); err != nil {
			return fileRaiseErrno(err, "read_line")
		}
		return fileRaiseErrno(readErr, "read_line")
	}
	if _, err := h.file.Seek(beginAt, io.SeekStart); err != nil {
		return fileRaiseErrno(err, "seeking")
	}
	if listLimit > 0 && listSize > listLimit {
		return types.Err(types.E_QUOTA)
	}
	return types.Ok(types.NewList(out))
}

func builtinFileWrite(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard {
		return types.Err(types.E_PERM)
	}
	if len(args) != 2 {
		return types.Err(types.E_ARGS)
	}
	h, invalid, ok := getFileHandle(ctx, args[0])
	if !ok {
		return invalid
	}
	if !h.canWrite() {
		return fileRaise(types.E_INVARG, "File is open read-only", args[0])
	}
	if args[1].Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}
	data, bad := fileOutputBytes(h, args[1].Str())
	if bad {
		return fileRaise(types.E_INVARG, "Invalid binary string", args[0])
	}
	h.positionMu.Lock()
	defer h.positionMu.Unlock()
	if len(data) == 0 {
		// fwrite writes nothing and leaves errno 0: Toast's "End of file".
		return fileRaiseErrno(nil, h.name)
	}
	n, err := h.file.Write(data)
	if err != nil {
		h.failed = true
		return fileRaiseErrno(err, h.name)
	}
	return types.Ok(types.NewInt(int64(n)))
}

// fileOutputBytes is the handle's out filter: a binary handle decodes ~XX
// escapes (bad reports an invalid one), a text handle writes the string.
func fileOutputBytes(h *mooFileHandle, s string) (data []byte, bad bool) {
	if h.binary {
		return decodeBinaryString(s)
	}
	return []byte(s), false
}

func builtinFileWriteline(ctx *Execution, args []types.Value) types.Result {
	if len(args) != 2 {
		return types.Err(types.E_ARGS)
	}
	return fileWriteLine(ctx, args[0], args[1])
}

// builtinFileWritelines is the Mongoose fork's file_writelines
// (src/fileio.cc:726-740): file_writeline for each line in order, stopping at
// the first error with the earlier lines written. An empty list checks
// nothing, not even the caller or the handle.
func builtinFileWritelines(ctx *Execution, args []types.Value) types.Result {
	if len(args) != 2 {
		return types.Err(types.E_ARGS)
	}
	if args[1].Type() != types.TYPE_LIST {
		return types.Err(types.E_TYPE)
	}
	result := types.Ok(types.NewInt(0))
	for _, line := range args[1].Elements() {
		if result = fileWriteLine(ctx, args[0], line); !result.IsNormal() {
			break
		}
	}
	return result
}

// fileWriteLine is the Mongoose fork's file_write_line (src/fileio.cc:677-716),
// shared by file_writeline and file_writelines: argument types first, then the
// caller, the handle and its mode, then the line and a newline.
func fileWriteLine(ctx *Execution, handle, line types.Value) types.Result {
	if handle.Type() != types.TYPE_INT {
		return fileArgTypeError("file_writeline", 1, types.TYPE_INT, handle)
	}
	if line.Type() != types.TYPE_STR {
		return fileArgTypeError("file_writeline", 2, types.TYPE_STR, line)
	}
	if !ctx.IsWizard {
		return types.Err(types.E_PERM)
	}
	h, invalid, ok := getFileHandle(ctx, handle)
	if !ok {
		return invalid
	}
	if !h.canWrite() {
		return fileRaise(types.E_INVARG, "File is open read-only", handle)
	}
	data, bad := fileOutputBytes(h, line.Str())
	if bad {
		return fileRaise(types.E_INVARG, "Invalid binary string", handle)
	}
	data = append(data, '\n')
	h.positionMu.Lock()
	defer h.positionMu.Unlock()
	if _, err := h.file.Write(data); err != nil {
		h.failed = true
		return fileRaiseErrno(err, h.name)
	}
	return types.Ok(types.NewInt(0))
}

// fileArgTypeError is Toast's make_arg_type_error_pack (src/functions.cc:202-212).
func fileArgTypeError(function string, position int, expected types.TypeCode, actual types.Value) types.Result {
	message := fmt.Sprintf("Type mismatch (args[%d] of %s() expected %s; got %s)", position, function, expected.ToastName(), actual.Type().ToastName())
	return fileRaise(types.E_TYPE, message, types.NewInt(0))
}

func builtinFileFlush(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard {
		return types.Err(types.E_PERM)
	}
	if len(args) != 1 {
		return types.Err(types.E_ARGS)
	}
	if _, invalid, ok := getFileHandle(ctx, args[0]); !ok {
		return invalid
	}
	// Toast's fflush empties stdio's buffer into the file
	// (src/fileio.cc:841). Barn writes straight to the file and keeps no
	// buffer, so there is nothing to write; fflush does not fsync either.
	return types.Ok(types.NewInt(0))
}

// parseSeekWhence accepts only the names Toast's file_seek compares
// case-insensitively (src/fileio.cc:916-923).
func parseSeekWhence(v types.Value) (int, bool) {
	switch strings.ToUpper(v.Str()) {
	case "SEEK_SET":
		return io.SeekStart, true
	case "SEEK_CUR":
		return io.SeekCurrent, true
	case "SEEK_END":
		return io.SeekEnd, true
	}
	return 0, false
}

func builtinFileSeek(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard {
		return types.Err(types.E_PERM)
	}
	if len(args) != 3 {
		return types.Err(types.E_ARGS)
	}
	h, invalid, ok := getFileHandle(ctx, args[0])
	if !ok {
		return invalid
	}
	if args[1].Type() != types.TYPE_INT || args[2].Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}
	whence, ok := parseSeekWhence(args[2])
	if !ok {
		return fileRaise(types.E_INVARG, "Invalid whence", types.NewInt(0))
	}
	h.positionMu.Lock()
	defer h.positionMu.Unlock()
	if _, err := h.file.Seek(args[1].Int(), whence); err != nil {
		return fileRaiseErrno(err, h.name)
	}
	// fseek clears the end-of-file indicator, not the error indicator.
	h.eof = false
	return types.Ok(types.NewInt(0))
}

func builtinFileTell(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard {
		return types.Err(types.E_PERM)
	}
	if len(args) != 1 {
		return types.Err(types.E_ARGS)
	}
	h, invalid, ok := getFileHandle(ctx, args[0])
	if !ok {
		return invalid
	}
	h.positionMu.Lock()
	defer h.positionMu.Unlock()
	pos, err := h.file.Seek(0, io.SeekCurrent)
	if err != nil {
		return fileRaiseErrno(err, h.name)
	}
	return types.Ok(types.NewInt(pos))
}

// builtinFileEOF is feof(): true only once a read has reached the end of the
// file, until a seek or rewind (src/fileio.cc:974-995).
func builtinFileEOF(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard {
		return types.Err(types.E_PERM)
	}
	if len(args) != 1 {
		return types.Err(types.E_ARGS)
	}
	h, invalid, ok := getFileHandle(ctx, args[0])
	if !ok {
		return invalid
	}
	h.positionMu.Lock()
	defer h.positionMu.Unlock()
	if h.eof {
		return types.Ok(types.NewInt(1))
	}
	return types.Ok(types.NewInt(0))
}

// fileStatFromValue is Toast's file_stat (src/fileio.cc:1005-1036): stat a
// path name or fstat an open handle, raising Toast's error otherwise.
func fileStatFromValue(ctx *Execution, v types.Value) (os.FileInfo, types.Result, bool) {
	if v.Type() == types.TYPE_STR {
		name := v.Str()
		path, ok := fileIOPath(name)
		if !ok {
			return nil, fileInvalidPathname(name), false
		}
		root, err := os.OpenRoot("files")
		if err != nil {
			return nil, fileRaiseErrno(err, name), false
		}
		defer func() { _ = root.Close() }()
		st, err := root.Stat(path)
		if err != nil {
			return nil, fileRaiseErrno(err, name), false
		}
		return st, types.Result{}, true
	}
	h, invalid, ok := getFileHandle(ctx, v)
	if !ok {
		return nil, invalid, false
	}
	st, err := h.file.Stat()
	if err != nil {
		return nil, fileRaiseErrno(err, h.name), false
	}
	return st, types.Result{}, true
}

// fileTypeString is Toast's file_type_string: a character device is
// "unknown" there too.
func fileTypeString(mode os.FileMode) string {
	switch {
	case mode.IsRegular():
		return "reg"
	case mode.IsDir():
		return "dir"
	case mode&os.ModeNamedPipe != 0:
		return "fifo"
	case mode&os.ModeDevice != 0 && mode&os.ModeCharDevice == 0:
		return "block"
	case mode&os.ModeSocket != 0:
		return "socket"
	}
	return "unknown"
}

// fileModeString is Toast's file_mode_string: the permission bits in octal.
func fileModeString(mode os.FileMode) string {
	return fmt.Sprintf("%03o", uint32(mode.Perm()))
}

// fileStatBuiltin runs a stat-family builtin: wizard only, one path or
// handle, then report reads what it needs from the stat result.
func fileStatBuiltin(ctx *Execution, args []types.Value, report func(os.FileInfo) types.Value) types.Result {
	if !ctx.IsWizard {
		return types.Err(types.E_PERM)
	}
	if len(args) != 1 {
		return types.Err(types.E_ARGS)
	}
	st, failure, ok := fileStatFromValue(ctx, args[0])
	if !ok {
		return failure
	}
	return types.Ok(report(st))
}

func builtinFileSize(ctx *Execution, args []types.Value) types.Result {
	return fileStatBuiltin(ctx, args, func(st os.FileInfo) types.Value { return types.NewInt(st.Size()) })
}

func builtinFileMode(ctx *Execution, args []types.Value) types.Result {
	return fileStatBuiltin(ctx, args, func(st os.FileInfo) types.Value { return types.NewStr(fileModeString(st.Mode())) })
}

func builtinFileLastModify(ctx *Execution, args []types.Value) types.Result {
	return fileStatBuiltin(ctx, args, func(st os.FileInfo) types.Value { return types.NewInt(st.ModTime().Unix()) })
}

func builtinFileLastAccess(ctx *Execution, args []types.Value) types.Result {
	return fileStatBuiltin(ctx, args, func(st os.FileInfo) types.Value {
		atime, _ := fileAccessChangeTimes(st)
		return types.NewInt(atime)
	})
}

func builtinFileLastChange(ctx *Execution, args []types.Value) types.Result {
	return fileStatBuiltin(ctx, args, func(st os.FileInfo) types.Value {
		_, ctime := fileAccessChangeTimes(st)
		return types.NewInt(ctime)
	})
}

// builtinFileStat returns Toast's {size, type, mode, "", "", atime, mtime,
// ctime} (src/fileio.cc:1198-1228).
func builtinFileStat(ctx *Execution, args []types.Value) types.Result {
	return fileStatBuiltin(ctx, args, func(st os.FileInfo) types.Value {
		atime, ctime := fileAccessChangeTimes(st)
		return types.NewList([]types.Value{
			types.NewInt(st.Size()),
			types.NewStr(fileTypeString(st.Mode())),
			types.NewStr(fileModeString(st.Mode())),
			types.NewStr(""),
			types.NewStr(""),
			types.NewInt(atime),
			types.NewInt(st.ModTime().Unix()),
			types.NewInt(ctime),
		})
	})
}

func builtinFileType(ctx *Execution, args []types.Value) types.Result {
	return fileStatBuiltin(ctx, args, func(st os.FileInfo) types.Value { return types.NewStr(fileTypeString(st.Mode())) })
}

// withFilesRoot opens the files root, runs op on the os.Root path for name,
// and raises Toast's error for a refused name or a failure, with value as the
// error value Toast gives (the name, or a fixed tag).
func withFilesRoot(name, value string, op func(root *os.Root, path string) error) types.Result {
	path, ok := fileIOPath(name)
	if !ok {
		return fileInvalidPathname(name)
	}
	root, err := os.OpenRoot("files")
	if err != nil {
		return fileRaiseErrno(err, value)
	}
	defer func() { _ = root.Close() }()
	if err := op(root, path); err != nil {
		return fileRaiseErrno(err, value)
	}
	return types.Ok(types.NewInt(0))
}

func builtinFileRemove(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard {
		return types.Err(types.E_PERM)
	}
	if len(args) != 1 {
		return types.Err(types.E_ARGS)
	}
	if args[0].Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}
	name := args[0].Str()
	return withFilesRoot(name, name, func(root *os.Root, path string) error {
		if path == "." {
			// remove("files/"): unlink, then rmdir, of the files directory.
			return os.Remove("files/")
		}
		return root.Remove(path)
	})
}

func builtinFileRename(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard {
		return types.Err(types.E_PERM)
	}
	if len(args) != 2 {
		return types.Err(types.E_ARGS)
	}
	if args[0].Type() != types.TYPE_STR || args[1].Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}
	// Toast checks the source with str_dup(file_resolve_path(from)), which
	// never yields NULL, so a refused source is renamed as "" and fails with
	// ENOENT; only the destination raises "Invalid pathname"
	// (src/fileio.cc:1410-1421).
	from, fromOK := fileIOPath(args[0].Str())
	return withFilesRoot(args[1].Str(), "rename", func(root *os.Root, to string) error {
		switch {
		case !fromOK:
			return syscall.ENOENT
		case from == ".":
			// rename("files/", "files/..."): a directory cannot move into itself.
			return syscall.EINVAL
		}
		return root.Rename(from, to)
	})
}

func builtinFileMkdir(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard {
		return types.Err(types.E_PERM)
	}
	if len(args) != 1 {
		return types.Err(types.E_ARGS)
	}
	if args[0].Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}
	name := args[0].Str()
	if path, ok := fileIOPath(name); ok && path == "." {
		// mkdir("files/"): the one way the files directory is (re)created;
		// nothing else creates it (src/fileio.cc:1336).
		if err := os.Mkdir("files/", 0o777); err != nil {
			return fileRaiseErrno(err, name)
		}
		return types.Ok(types.NewInt(0))
	}
	return withFilesRoot(name, name, func(root *os.Root, path string) error {
		return root.Mkdir(path, 0o777)
	})
}

func builtinFileRmdir(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard {
		return types.Err(types.E_PERM)
	}
	if len(args) != 1 {
		return types.Err(types.E_ARGS)
	}
	if args[0].Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}
	name := args[0].Str()
	path, ok := fileIOPath(name)
	if !ok {
		return fileInvalidPathname(name)
	}
	if path == "." {
		// rmdir("files/"): the directory that holds every other file.
		if err := syscall.Rmdir("files/"); err != nil {
			return fileRaiseErrno(err, name)
		}
		return types.Ok(types.NewInt(0))
	}
	root, err := os.OpenRoot("files")
	if err != nil {
		return fileRaiseErrno(err, name)
	}
	defer func() { _ = root.Close() }()
	if err := rmdirInRoot(root, path); err != nil {
		return fileRaiseErrno(err, name)
	}
	return types.Ok(types.NewInt(0))
}

func builtinFileChmod(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard {
		return types.Err(types.E_PERM)
	}
	if len(args) != 2 {
		return types.Err(types.E_ARGS)
	}
	if args[0].Type() != types.TYPE_STR || args[1].Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}
	// Toast validates the mode string, exactly three octal digits, before the
	// path (file_chmodstr_to_mode, src/fileio.cc:1435-1468).
	modeStr := args[1].Str()
	invalidMode := fileRaise(types.E_INVARG, "Invalid mode string", types.NewInt(0))
	if len(modeStr) != 3 {
		return invalidMode
	}
	var perm os.FileMode
	for i := 0; i < 3; i++ {
		c := modeStr[i]
		if c < '0' || c > '7' {
			return invalidMode
		}
		perm = perm*8 + os.FileMode(c-'0')
	}
	return withFilesRoot(args[0].Str(), "chmod", func(root *os.Root, path string) error {
		return root.Chmod(path, perm)
	})
}

// builtinFileList is Toast's file_list (src/fileio.cc:1250-1317): the names in
// a directory in the order the directory gives them, or with a true second
// argument {name, type, mode, size} for each.
func builtinFileList(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard {
		return types.Err(types.E_PERM)
	}
	if len(args) < 1 || len(args) > 2 {
		return types.Err(types.E_ARGS)
	}
	if args[0].Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}
	detailed := len(args) == 2 && args[1].Truthy()
	name := args[0].Str()
	var out []types.Value
	result := withFilesRoot(name, name, func(root *os.Root, path string) error {
		dir, err := root.Open(path)
		if err != nil {
			return err
		}
		defer func() { _ = dir.Close() }()
		// File.ReadDir keeps the directory's own order (os.ReadDir sorts).
		entries, err := dir.ReadDir(-1)
		if err != nil {
			return err
		}
		out = make([]types.Value, 0, len(entries))
		for _, e := range entries {
			if !detailed {
				out = append(out, types.NewStr(e.Name()))
				continue
			}
			st, err := root.Stat(path + "/" + e.Name())
			if err != nil {
				return err
			}
			out = append(out, types.NewList([]types.Value{
				types.NewStr(e.Name()),
				types.NewStr(fileTypeString(st.Mode())),
				types.NewStr(fileModeString(st.Mode())),
				types.NewInt(st.Size()),
			}))
		}
		return nil
	})
	if result.IsError() {
		return result
	}
	return types.Ok(types.NewList(out))
}

func builtinFileHandles(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard {
		return types.Err(types.E_PERM)
	}
	if len(args) != 0 {
		return types.Err(types.E_ARGS)
	}
	ctx.Session.runtime.files.mu.Lock()
	ids := make([]int64, 0, len(ctx.Session.runtime.files.handles))
	for id, h := range ctx.Session.runtime.files.handles {
		if h.file != nil {
			ids = append(ids, id)
		}
	}
	ctx.Session.runtime.files.mu.Unlock()
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	out := make([]types.Value, 0, len(ids))
	for _, id := range ids {
		out = append(out, types.NewInt(id))
	}
	return types.Ok(types.NewList(out))
}

func builtinFileCountLines(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard {
		return types.Err(types.E_PERM)
	}
	if len(args) != 1 {
		return types.Err(types.E_ARGS)
	}
	h, invalid, ok := getFileHandle(ctx, args[0])
	if !ok {
		return invalid
	}
	if !h.canRead() {
		return fileRaise(types.E_INVARG, "File is open write-only", args[0])
	}
	h.positionMu.Lock()
	defer h.positionMu.Unlock()
	// Toast rewinds, clearing both stdio indicators, and counts getline
	// results until one fails; a failure ends the count, it is not raised
	// (src/fileio.cc:1563-1595). rewind() reports nothing, so neither does a
	// failed seek here.
	h.eof, h.failed = false, false
	_, _ = h.file.Seek(0, io.SeekStart)
	reader := bufio.NewReader(h.file)
	count := int64(0)
	pendingLine := false
	for {
		fragment, err := reader.ReadSlice('\n')
		pendingLine = pendingLine || len(fragment) > 0
		switch err {
		case nil:
			count++
			pendingLine = false
		case bufio.ErrBufferFull:
			continue
		case io.EOF:
			if pendingLine {
				count++
			}
			h.eof = true
			return types.Ok(types.NewInt(count))
		default:
			h.failed = true
			return types.Ok(types.NewInt(count))
		}
	}
}

// readFileGrepLine retains only a bounded result and the bytes needed to
// recognize a match spanning fragments. A long nonmatching line is skipped.
func readFileGrepLine(reader *bufio.Reader, needle []byte, limit int) (line string, seen, matched, tooLong bool, err error) {
	var output strings.Builder
	var overlap []byte
	var last [1]byte
	pending := last[:0]
	matched = len(needle) == 0
	consume := func(data []byte) {
		if !matched {
			overlap = append(overlap, data...)
			matched = bytes.Contains(overlap, needle)
			retain := min(len(needle)-1, len(overlap))
			copy(overlap, overlap[len(overlap)-retain:])
			overlap = overlap[:retain]
		}
		if !tooLong {
			tooLong = limit >= 0 && len(data) > limit-output.Len()
			if !tooLong {
				output.Write(data)
			}
		}
	}
	for {
		var fragment []byte
		fragment, err = reader.ReadSlice('\n')
		seen = seen || len(fragment) > 0
		if err != nil && err != io.EOF && err != bufio.ErrBufferFull {
			return "", seen, false, false, err
		}
		fragment = bytes.TrimSuffix(fragment, []byte{'\n'})
		if len(fragment) > 0 {
			consume(pending)
			consume(fragment[:len(fragment)-1])
			last[0] = fragment[len(fragment)-1]
			pending = last[:1]
		}
		if err != bufio.ErrBufferFull {
			consume(pending)
			return output.String(), seen, matched, tooLong, err
		}
	}
}

func builtinFileGrep(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard {
		return types.Err(types.E_PERM)
	}
	if len(args) < 2 || len(args) > 3 {
		return types.Err(types.E_ARGS)
	}
	h, invalid, ok := getFileHandle(ctx, args[0])
	if !ok {
		return invalid
	}
	if args[1].Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}
	matchAll := false
	if len(args) == 3 {
		var ok bool
		if matchAll, ok = flagArg(args[2]); !ok {
			return types.Err(types.E_TYPE)
		}
	}
	if !h.canRead() {
		return fileRaise(types.E_INVARG, "File is open write-only", args[0])
	}
	h.positionMu.Lock()
	defer h.positionMu.Unlock()
	// As file_count_lines: rewind, then a failing getline ends the search
	// without raising (src/fileio.cc:1501-1557). Lines are returned raw, a
	// carriage return included; only the newline is removed.
	h.eof, h.failed = false, false
	_, _ = h.file.Seek(0, io.SeekStart)
	needle := []byte(args[1].Str())
	reader := bufio.NewReader(h.file)
	out := make([]types.Value, 0)
	lineNum := int64(0)
	listLimit := ctx.Session.ListValueLimitForTask(ctx.Context)
	listSize := types.ListBytes(nil)
	stringLimit := fileStringLimit(ctx)
	emptyEntry := types.NewList([]types.Value{types.NewStr(""), types.NewInt(0)})
	for {
		limit := fileListStringLimit(stringLimit, listLimit, listSize, emptyEntry)
		line, seen, matched, tooLong, err := readFileGrepLine(reader, needle, limit)
		if err != nil && err != io.EOF {
			h.failed = true
			break
		}
		if err == io.EOF {
			h.eof = true
		}
		if !seen {
			break
		}
		lineNum++
		if matched {
			if tooLong {
				return types.Err(types.E_QUOTA)
			}
			entry := types.NewList([]types.Value{
				types.NewStr(line),
				types.NewInt(lineNum),
			})
			listSize += types.ValueBytes(entry)
			if listLimit > 0 && listSize > listLimit {
				return types.Err(types.E_QUOTA)
			}
			out = append(out, entry)
			if !matchAll {
				if _, seekErr := h.file.Seek(-int64(reader.Buffered()), io.SeekCurrent); seekErr != nil {
					h.failed = true
				}
				break
			}
		}
		if err == io.EOF {
			break
		}
	}
	if listLimit > 0 && listSize > listLimit {
		return types.Err(types.E_QUOTA)
	}
	return types.Ok(types.NewList(out))
}

func fileioDescriptors() []Descriptor {
	return []Descriptor{
		function("file_open", builtinFileOpen, 2, 2, 2, 2).withEffect(Irreversible),
		function("file_close", builtinFileClose, 1, 1, 0).withEffect(Irreversible),
		function("file_name", builtinFileName, 1, 1, 0),
		function("file_openmode", builtinFileOpenmode, 1, 1, 0),
		function("file_read", builtinFileRead, 2, 2, 0, 0).withEffect(Irreversible),
		function("file_readline", builtinFileReadline, 1, 1, 0).withEffect(Irreversible),
		function("file_readlines", builtinFileReadlines, 3, 3, 0, 0, 0).withEffect(Irreversible),
		function("file_write", builtinFileWrite, 2, 2, 0, 2).withEffect(Irreversible),
		function("file_writeline", builtinFileWriteline, 2, 2, 0, 2).withEffect(Irreversible),
		function("file_writelines", builtinFileWritelines, 2, 2, -1, 4).withEffect(Irreversible),
		function("file_flush", builtinFileFlush, 1, 1, 0).withEffect(Irreversible),
		function("file_seek", builtinFileSeek, 3, 3, 0, 0, 2).withEffect(Irreversible),
		function("file_tell", builtinFileTell, 1, 1, 0),
		function("file_eof", builtinFileEOF, 1, 1, 0),
		function("file_size", builtinFileSize, 1, 1, -1),
		function("file_mode", builtinFileMode, 1, 1, -1),
		function("file_last_access", builtinFileLastAccess, 1, 1, -1),
		function("file_last_change", builtinFileLastChange, 1, 1, -1),
		function("file_last_modify", builtinFileLastModify, 1, 1, -1),
		function("file_stat", builtinFileStat, 1, 1, -1),
		function("file_type", builtinFileType, 1, 1, -1),
		function("file_remove", builtinFileRemove, 1, 1, 2).withEffect(Irreversible),
		function("file_rename", builtinFileRename, 2, 2, 2, 2).withEffect(Irreversible),
		function("file_mkdir", builtinFileMkdir, 1, 1, 2).withEffect(Irreversible),
		function("file_rmdir", builtinFileRmdir, 1, 1, 2).withEffect(Irreversible),
		function("file_chmod", builtinFileChmod, 2, 2, 2, 2).withEffect(Irreversible),
		function("file_list", builtinFileList, 1, 2, 2, -1),
		function("file_handles", builtinFileHandles, 0, 0),
		function("file_count_lines", builtinFileCountLines, 1, 1, 0).withEffect(Irreversible),
		function("file_grep", builtinFileGrep, 2, 3, 0, 2, argFlag).withEffect(Irreversible),
	}
}
