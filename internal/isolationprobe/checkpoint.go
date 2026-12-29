package isolationprobe

// Checkpoint pause points, one per boundary of the Jepsen checkpoint
// interruption table. Each name is bound to one call site in db/format.
const (
	// CheckpointCapture: the world/task snapshot is taken, still inside the
	// checkpoint barrier; nothing is written to the temporary file yet.
	CheckpointCapture = "checkpoint/capture"
	// CheckpointSerialize: the temporary database is written but not synced.
	CheckpointSerialize = "checkpoint/serialize"
	// CheckpointStaged: the temporary database is synced; the output database
	// is not yet replaced.
	CheckpointStaged = "checkpoint/staged"
	// CheckpointDatabaseRenamed: the output database is replaced; its directory
	// is not yet synced.
	CheckpointDatabaseRenamed = "checkpoint/database-renamed"
)

// CheckpointPoints lists every checkpoint pause point.
var CheckpointPoints = []string{
	CheckpointCapture,
	CheckpointSerialize,
	CheckpointStaged,
	CheckpointDatabaseRenamed,
}
