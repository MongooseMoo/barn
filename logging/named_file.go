package logging

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// NamedFile appends to an operator-selected path and can reopen it after
// external rotation.
type NamedFile struct {
	mu   sync.Mutex
	path string
	file *os.File
}

func OpenNamedFile(path string) (*NamedFile, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	file, err := appendLog(path)
	if err != nil {
		return nil, err
	}
	return &NamedFile{path: path, file: file}, nil
}

func (f *NamedFile) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.file.Write(p)
}

func (f *NamedFile) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.file.Close()
}

// Reopen retains the current sink if opening the replacement fails.
func (f *NamedFile) Reopen() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	next, err := appendLog(f.path)
	if err != nil {
		return err
	}
	previous := f.file
	f.file = next
	return previous.Close()
}

func appendLog(path string) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open named log %s: %w", path, err)
	}
	return file, nil
}
