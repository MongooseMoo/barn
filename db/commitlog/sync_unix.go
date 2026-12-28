//go:build !windows

package commitlog

import (
	"errors"
	"os"
)

// syncDirectory makes the names of new files in dir survive a power cut.
func syncDirectory(dir string) error {
	directory, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(directory.Sync(), directory.Close())
}
