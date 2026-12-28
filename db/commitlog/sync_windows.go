package commitlog

// Windows has no call that syncs a directory.
func syncDirectory(string) error { return nil }
