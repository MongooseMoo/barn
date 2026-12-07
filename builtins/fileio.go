package builtins

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"

	"github.com/MongooseMoo/barn/types"
)

type mooFileHandle struct {
	// Serialize stdio operations and buffered close.
	positionMu sync.Mutex
	closeState atomic.Uint32
	regular    bool
	id         int64
	// file is nil while file_open holds the number for a file it is opening.
	file *os.File
	// name is the name given to file_open, which Toast's file_name and
	// errors return (src/fileio.cc:145).
	name   string
	mode   string
	binary bool
	// stream is the stdio FILE Toast reads and writes through, guarded by
	// positionMu; stdio creates it on first use.
	stream *stdioStream
}

const (
	fileReadIdle = iota
	fileReadActive
	fileClosing
)

// stdio returns the handle's stdio stream. Call it with positionMu held.
func (h *mooFileHandle) stdio() *stdioStream {
	if h.stream == nil {
		h.stream = newStdioStream(h.file, h.mode[0], h.mode[1] == '+')
		if !h.regular {
			h.stream.closeState = &h.closeState
		}
	}
	return h.stream
}

// lockStdio locks the handle and clears errno. A handle detached by close can
// still be held by an operation that looked it up before acquiring positionMu.
func (h *mooFileHandle) lockStdio() *stdioStream {
	h.positionMu.Lock()
	if h.closeState.Load() == fileClosing {
		h.positionMu.Unlock()
		return nil
	}
	s := h.stdio()
	s.errno = nil
	return s
}

// closeFile flushes and closes unless an OS read already has the descriptor.
// Starting close also prevents a later nonregular read from blocking.
func (h *mooFileHandle) closeFile() error {
	if h.closeState.Swap(fileClosing) == fileReadActive {
		return h.file.Close()
	}
	h.positionMu.Lock()
	defer h.positionMu.Unlock()
	return h.stdio().close()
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

// fileIOPath is Toast's file_resolve_path (src/fileio.cc:278-337): a name
// starting with ".." or containing "/." is refused (file_verify_path);
// anything else, the empty name included, is "files/" followed by the name
// without one leading "/". Nothing else is checked, so a symbolic link inside
// files/ is followed wherever it leads, as Toast follows it.
func fileIOPath(name string) (string, bool) {
	if len(name) > 1 && name[0] == '.' && name[1] == '.' || strings.Contains(name, "/.") {
		return "", false
	}
	path := strings.TrimPrefix(name, "/")
	// Where "\" also separates components (Windows, which Toast does not run
	// on), the checks above do not see a "..\" component; refuse one as "../"
	// is refused.
	if filepath.Separator != '/' {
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
	}
	return "files/" + path, true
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
// no errno keeps Go's text.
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
	return lookupFileHandle(ctx, v, false)
}

func lookupFileHandle(ctx *Execution, v types.Value, detach bool) (*mooFileHandle, types.Result, bool) {
	if v.Type() != types.TYPE_INT {
		return nil, fileInvalidHandle(v), false
	}
	ctx.Session.runtime.files.mu.Lock()
	defer ctx.Session.runtime.files.mu.Unlock()
	handle := ctx.Session.runtime.files.handles[v.Int()]
	if handle == nil || handle.file == nil {
		return nil, fileInvalidHandle(v), false
	}
	if detach {
		releaseFileHandleLocked(ctx, v.Int())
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
	releaseFileHandleLocked(ctx, id)
}

func releaseFileHandleLocked(ctx *Execution, id int64) {
	files := &ctx.Session.runtime.files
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
	handle := &mooFileHandle{id: id, file: f, name: name, mode: mode.Str(), binary: binary, regular: regular}
	handle.stdio()
	ctx.Session.runtime.files.mu.Lock()
	ctx.Session.runtime.files.handles[id] = handle
	ctx.Session.runtime.files.mu.Unlock()
	return types.Ok(types.NewInt(id))
}

// openInFilesRoot is fopen's open(2) of the resolved path.
func openInFilesRoot(path string, flags int) (*os.File, error) {
	return os.OpenFile(path, flags, 0o666)
}

func builtinFileClose(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard {
		return types.Err(types.E_PERM)
	}
	if len(args) != 1 {
		return types.Err(types.E_ARGS)
	}
	h, invalid, ok := lookupFileHandle(ctx, args[0], true)
	if !ok {
		return invalid
	}
	_ = h.closeFile()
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

// fileReadBufferLength is Toast's FILE_IO_BUFFER_LENGTH: file_read asks
// fread for at most this much at a time (src/fileio.cc:772-789).
const fileReadBufferLength = 4096

// builtinFileRead is Toast's file_read: fread chunks until it has the record
// length or a chunk comes back empty; nothing at all is an error.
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
	recordLength := args[1].Int()
	if recordLength <= 0 {
		return fileRaise(types.E_INVARG, "Record length must be positive", args[1])
	}
	s := h.lockStdio()
	if s == nil {
		return fileInvalidHandle(args[0])
	}
	defer h.positionMu.Unlock()
	limit := fileStringLimit(ctx)
	if h.regular && limit > 0 {
		// Barn's string limit: refuse a result that cannot fit before reading
		// anything from a regular file.
		if position, ok := s.ftell(); ok {
			if info, err := h.file.Stat(); err == nil && min(recordLength, max(0, info.Size()-position)) > int64(limit) {
				return types.Err(types.E_QUOTA)
			}
		}
		s.errno = nil
	}
	chunk, pooled, pool := borrowFileReadBuffer(fileReadBufferLength)
	if pool != nil {
		defer pool.Put(pooled)
	}
	var output strings.Builder
	total := int64(0)
	for {
		read := s.fread(chunk[:min(int64(len(chunk)), recordLength-total)])
		if read == 0 && total == 0 {
			return fileRaiseErrno(s.errno, h.name)
		}
		if !appendFileText(&output, chunk[:read], h.binary, limit) {
			return types.Err(types.E_QUOTA)
		}
		total += int64(read)
		if read == 0 || total >= recordLength {
			break
		}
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
	s := h.lockStdio()
	if s == nil {
		return fileInvalidHandle(args[0])
	}
	defer h.positionMu.Unlock()
	var output strings.Builder
	limit := fileStringLimit(ctx)
	quotaExceeded := false
	if !s.getline(func(piece []byte) {
		if !quotaExceeded {
			quotaExceeded = !appendFileText(&output, piece, h.binary, limit)
		}
	}) {
		return fileRaiseErrno(s.errno, "readline")
	}
	if quotaExceeded {
		return types.Err(types.E_QUOTA)
	}
	return types.Ok(types.NewStr(output.String()))
}

// builtinFileReadlines is Toast's file_readlines (src/fileio.cc:580-671): it
// rewinds, skips to line start, collects lines up to end and seeks back to
// the start line. Running out of lines before the start line raises with
// errno ("End of file" at the end) and leaves the stream where it stopped.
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
	s := h.lockStdio()
	if s == nil {
		return fileInvalidHandle(args[0])
	}
	defer h.positionMu.Unlock()
	s.rewind()
	// Each line keeps its newline for the handle's filter, as Toast applies
	// the file_type in_filter to getline's whole result: binary mode encodes
	// it as "~0A", text mode drops it (src/fileio.cc:633, src/utils.cc
	// raw_bytes_to_binary / raw_bytes_to_clean).
	skip := func([]byte) {}
	current := int64(0)
	got := true
	for current != start-1 {
		if got = s.getline(skip); !got {
			break
		}
		current++
	}
	if start-1 != 0 && !got {
		return fileRaiseErrno(s.errno, "read_line")
	}
	beginAt, ok := s.ftell()
	if !ok {
		return fileRaiseErrno(s.errno, "read_line")
	}
	out := make([]types.Value, 0)
	listLimit := ctx.Session.ListValueLimitForTask(ctx.Context)
	listSize := types.ListBytes(nil)
	stringLimit := fileStringLimit(ctx)
	quotaExceeded := false
	for current != end && !quotaExceeded {
		var output strings.Builder
		limit := fileListStringLimit(stringLimit, listLimit, listSize, types.NewStr(""))
		if !s.getline(func(piece []byte) {
			if !quotaExceeded {
				quotaExceeded = !appendFileText(&output, piece, h.binary, limit)
			}
		}) {
			break
		}
		current++
		value := types.NewStr(output.String())
		listSize += types.ValueBytes(value)
		quotaExceeded = quotaExceeded || listLimit > 0 && listSize > listLimit
		out = append(out, value)
	}
	if !s.seekoff(beginAt, stdioSeekSet) {
		return fileRaiseErrno(s.errno, "seeking")
	}
	if quotaExceeded {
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
	s := h.lockStdio()
	if s == nil {
		return fileInvalidHandle(args[0])
	}
	defer h.positionMu.Unlock()
	written := s.fwrite(data)
	if written == 0 {
		// fwrite of nothing leaves errno 0: Toast's "End of file".
		return fileRaiseErrno(s.errno, h.name)
	}
	if h.mode[3] == 'f' && !s.fflush() {
		return fileRaiseErrno(s.errno, h.name)
	}
	return types.Ok(types.NewInt(int64(written)))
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
	s := h.lockStdio()
	if s == nil {
		return fileInvalidHandle(handle)
	}
	defer h.positionMu.Unlock()
	if !s.fputs(data) || !s.fputc('\n') {
		return fileRaiseErrno(s.errno, h.name)
	}
	if h.mode[3] == 'f' && !s.fflush() {
		return fileRaiseErrno(s.errno, h.name)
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
	h, invalid, ok := getFileHandle(ctx, args[0])
	if !ok {
		return invalid
	}
	s := h.lockStdio()
	if s == nil {
		return fileInvalidHandle(args[0])
	}
	defer h.positionMu.Unlock()
	if !s.fflush() {
		return fileRaiseErrno(s.errno, "flushing")
	}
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
	s := h.lockStdio()
	if s == nil {
		return fileInvalidHandle(args[0])
	}
	defer h.positionMu.Unlock()
	if !s.seekoff(args[1].Int(), whence) {
		return fileRaiseErrno(s.errno, h.name)
	}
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
	s := h.lockStdio()
	if s == nil {
		return fileInvalidHandle(args[0])
	}
	defer h.positionMu.Unlock()
	pos, ok := s.ftell()
	if !ok {
		return fileRaiseErrno(s.errno, h.name)
	}
	return types.Ok(types.NewInt(pos))
}

// builtinFileEOF is feof(): the stream's end-of-file indicator
// (src/fileio.cc:974-995).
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
	s := h.lockStdio()
	if s == nil {
		return fileInvalidHandle(args[0])
	}
	defer h.positionMu.Unlock()
	if s.eof {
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
		st, err := os.Stat(path)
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

// withFilePath runs op on the resolved path for name and raises Toast's
// error for a refused name or a failure, with value as the error value Toast
// gives (the name, or a fixed tag).
func withFilePath(name, value string, op func(path string) error) types.Result {
	path, ok := fileIOPath(name)
	if !ok {
		return fileInvalidPathname(name)
	}
	if err := op(path); err != nil {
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
	// remove(3): unlink, or rmdir for a directory.
	return withFilePath(name, name, fileRemove)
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
	// never yields NULL, so a refused source is renamed as "" (ENOENT); only
	// the destination raises "Invalid pathname" (src/fileio.cc:1410-1421).
	from, ok := fileIOPath(args[0].Str())
	if !ok {
		from = ""
	}
	// rename(2) itself: os.Rename refuses an existing directory destination,
	// which rename(2) may replace.
	return withFilePath(args[1].Str(), "rename", func(to string) error {
		return syscall.Rename(from, to)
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
	// mkdir(path, 0777); file_mkdir("") is mkdir("files/"), the one way the
	// files directory is (re)created (src/fileio.cc:1336).
	return withFilePath(name, name, func(path string) error {
		return os.Mkdir(path, 0o777)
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
	// rmdir(2): a regular file or a symbolic link is refused with ENOTDIR and
	// left in place (src/fileio.cc:1362).
	return withFilePath(name, name, fileRmdir)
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
	return withFilePath(args[0].Str(), "chmod", func(path string) error {
		return os.Chmod(path, perm)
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
	result := withFilePath(name, name, func(path string) error {
		dir, err := os.Open(path)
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
			st, err := os.Stat(path + "/" + e.Name())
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

// builtinFileCountLines is Toast's file_count_lines (src/fileio.cc:1563-1595):
// rewind, then count getline results until one fails; a failure ends the
// count, it is not raised.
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
	s := h.lockStdio()
	if s == nil {
		return fileInvalidHandle(args[0])
	}
	defer h.positionMu.Unlock()
	s.rewind()
	count := int64(0)
	for s.getline(func([]byte) {}) {
		count++
	}
	return types.Ok(types.NewInt(count))
}

// fileGrepLine collects one getline result for file_grep: whether needle
// occurs in it, and the line Toast returns, without its newline and cut at
// its first NUL byte (str_dup of the line, src/fileio.cc:1538-1543). Only
// limit bytes of the line and the bytes needed to see a match spanning
// pieces are kept. The scratch slices are reused between lines.
type fileGrepLine struct {
	needle  []byte
	limit   int
	overlap []byte
	matched bool
	cut     bool
	tooLong bool
	output  []byte
}

func (g *fileGrepLine) reset(limit int) {
	g.limit = limit
	g.overlap = g.overlap[:0]
	g.matched = len(g.needle) == 0
	g.cut = false
	g.tooLong = false
	g.output = g.output[:0]
}

func (g *fileGrepLine) take(piece []byte) {
	if !g.matched {
		search := piece
		if len(g.overlap) > 0 {
			g.overlap = append(g.overlap, piece...)
			search = g.overlap
		}
		g.matched = bytes.Contains(search, g.needle)
		if !g.matched {
			if piece[len(piece)-1] == '\n' {
				return
			}
			retain := min(len(g.needle)-1, len(search))
			g.overlap = append(g.overlap[:0], search[len(search)-retain:]...)
		}
	}
	if g.cut || g.tooLong {
		return
	}
	piece = bytes.TrimSuffix(piece, []byte{'\n'})
	if nul := bytes.IndexByte(piece, 0); nul >= 0 {
		piece, g.cut = piece[:nul], true
	}
	if g.limit >= 0 && len(piece) > g.limit-len(g.output) {
		g.tooLong = true
		return
	}
	g.output = append(g.output, piece...)
}

// builtinFileGrep is Toast's file_grep (src/fileio.cc:1501-1557): rewind, then
// {line, number} for the first line containing the string, or for every one
// with a true third argument. A failing getline ends the search.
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
	s := h.lockStdio()
	if s == nil {
		return fileInvalidHandle(args[0])
	}
	defer h.positionMu.Unlock()
	s.rewind()
	line := fileGrepLine{needle: []byte(args[1].Str())}
	take := line.take
	out := make([]types.Value, 0)
	lineNum := int64(0)
	listLimit := ctx.Session.ListValueLimitForTask(ctx.Context)
	listSize := types.ListBytes(nil)
	stringLimit := fileStringLimit(ctx)
	emptyEntry := types.NewList([]types.Value{types.NewStr(""), types.NewInt(0)})
	for {
		line.reset(fileListStringLimit(stringLimit, listLimit, listSize, emptyEntry))
		if !s.getline(take) {
			break
		}
		lineNum++
		if !line.matched {
			continue
		}
		if line.tooLong {
			return types.Err(types.E_QUOTA)
		}
		entry := types.NewList([]types.Value{types.NewStr(string(line.output)), types.NewInt(lineNum)})
		listSize += types.ValueBytes(entry)
		if listLimit > 0 && listSize > listLimit {
			return types.Err(types.E_QUOTA)
		}
		out = append(out, entry)
		if !matchAll {
			break
		}
	}
	return types.Ok(types.NewList(out))
}

func fileioDescriptors() []Descriptor {
	return []Descriptor{
		function("file_open", Ambient, builtinFileOpen, 2, 2, 2, 2).withEffect(Irreversible),
		function("file_close", Ambient, builtinFileClose, 1, 1, 0).withEffect(Irreversible),
		function("file_name", Ambient, builtinFileName, 1, 1, 0),
		function("file_openmode", Ambient, builtinFileOpenmode, 1, 1, 0),
		function("file_read", Ambient, builtinFileRead, 2, 2, 0, 0).withEffect(Irreversible),
		function("file_readline", Ambient, builtinFileReadline, 1, 1, 0).withEffect(Irreversible),
		function("file_readlines", Ambient, builtinFileReadlines, 3, 3, 0, 0, 0).withEffect(Irreversible),
		function("file_write", Ambient, builtinFileWrite, 2, 2, 0, 2).withEffect(Irreversible),
		function("file_writeline", Ambient, builtinFileWriteline, 2, 2, 0, 2).withEffect(Irreversible),
		function("file_writelines", Ambient, builtinFileWritelines, 2, 2, -1, 4).withEffect(Irreversible),
		function("file_flush", Ambient, builtinFileFlush, 1, 1, 0).withEffect(Irreversible),
		function("file_seek", Ambient, builtinFileSeek, 3, 3, 0, 0, 2).withEffect(Irreversible),
		function("file_tell", Ambient, builtinFileTell, 1, 1, 0),
		function("file_eof", Ambient, builtinFileEOF, 1, 1, 0),
		function("file_size", Ambient, builtinFileSize, 1, 1, -1),
		function("file_mode", Ambient, builtinFileMode, 1, 1, -1),
		function("file_last_access", Ambient, builtinFileLastAccess, 1, 1, -1),
		function("file_last_change", Ambient, builtinFileLastChange, 1, 1, -1),
		function("file_last_modify", Ambient, builtinFileLastModify, 1, 1, -1),
		function("file_stat", Ambient, builtinFileStat, 1, 1, -1),
		function("file_type", Ambient, builtinFileType, 1, 1, -1),
		function("file_remove", Ambient, builtinFileRemove, 1, 1, 2).withEffect(Irreversible),
		function("file_rename", Ambient, builtinFileRename, 2, 2, 2, 2).withEffect(Irreversible),
		function("file_mkdir", Ambient, builtinFileMkdir, 1, 1, 2).withEffect(Irreversible),
		function("file_rmdir", Ambient, builtinFileRmdir, 1, 1, 2).withEffect(Irreversible),
		function("file_chmod", Ambient, builtinFileChmod, 2, 2, 2, 2).withEffect(Irreversible),
		function("file_list", Ambient, builtinFileList, 1, 2, 2, -1),
		function("file_handles", Ambient, builtinFileHandles, 0, 0),
		function("file_count_lines", Ambient, builtinFileCountLines, 1, 1, 0).withEffect(Irreversible),
		function("file_grep", Ambient, builtinFileGrep, 2, 3, 0, 2, argFlag).withEffect(Irreversible),
	}
}
