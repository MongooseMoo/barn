package commitlog

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
)

// checkWAL looks for damage SQLite would not report. SQLite reads a WAL file up
// to the first frame that is not valid and takes that for its end, which is
// right for a transaction a power cut interrupted. Every transaction is synced
// before the next begins, so an invalid frame with a later transaction behind it
// was once good. (https://www.sqlite.org/walformat.html)
func checkWAL(path string) error {
	file, err := os.Open(path + "-wal")
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	r := bufio.NewReaderSize(file, 1<<20)
	var header [32]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return endOfWAL(err) // not even its header was written
	}
	var order binary.ByteOrder = binary.LittleEndian
	magic := binary.BigEndian.Uint32(header[:])
	if magic&1 == 1 {
		order = binary.BigEndian
	}
	sum := walSum(order, [2]uint32{}, header[:24])
	pageSize := binary.BigEndian.Uint32(header[8:])
	if magic&^1 != 0x377f0682 || sum != walSumAt(header[24:]) || pageSize < 512 || pageSize > 65536 {
		return nil // SQLite does not use such a file at all
	}
	frame := make([]byte, 24+int(pageSize))
	invalid, committed := -1, false
	for n := 0; ; n++ {
		if _, err := io.ReadFull(r, frame); err != nil {
			return endOfWAL(err)
		}
		// A frame an earlier use of the file left has neither of our salts.
		salted := string(frame[8:16]) == string(header[16:24])
		ours := string(frame[8:12]) == string(header[16:20]) || string(frame[12:16]) == string(header[20:24])
		stored := walSumAt(frame[16:])
		matches := func() bool { return walSum(order, walSum(order, sum, frame[:8]), frame[24:]) == stored }
		valid := salted && matches()
		commits := binary.BigEndian.Uint32(frame[4:]) != 0
		if !valid && commits {
			// Was this mark itself damaged?
			clear(frame[4:8])
			commits = !matches()
		}
		switch {
		case invalid < 0 && !valid:
			// Frames of an earlier use of the file follow its end.
			invalid, committed = n, ours && commits
		case invalid >= 0 && valid && committed:
			return fmt.Errorf("frame %d of %s-wal is damaged, and frame %d after it belongs to a later transaction", invalid, path, n)
		case invalid >= 0 && ours && commits:
			committed = true
		}
		// A frame's sum goes on from the one before it as that was stored.
		sum = stored
	}
}

func endOfWAL(err error) error {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return nil
	}
	return err
}

func walSumAt(b []byte) [2]uint32 {
	return [2]uint32{binary.BigEndian.Uint32(b), binary.BigEndian.Uint32(b[4:])}
}

func walSum(order binary.ByteOrder, sum [2]uint32, data []byte) [2]uint32 {
	for ; len(data) >= 8; data = data[8:] {
		sum[0] += order.Uint32(data) + sum[1]
		sum[1] += order.Uint32(data[4:]) + sum[0]
	}
	return sum
}
