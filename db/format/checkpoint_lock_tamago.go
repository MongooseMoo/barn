//go:build tamago

package format

import "os"

// On bare metal Barn is the only program on the machine, so no other process
// can open the checkpoint: the in-process path lock (lockCheckpointPath) is
// the whole exclusion and the file lock has nothing to exclude.
const checkpointFileLockSupported = true

func lockCheckpointFile(*os.File, bool) error { return nil }

func unlockCheckpointFile(*os.File) {}
