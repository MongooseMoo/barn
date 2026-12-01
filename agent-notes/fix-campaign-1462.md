<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [ ] Confirm #1462 and deliver its fix through green PR checks.

# Restore Barn's previous loggers on cleanup

`cmd/barn/main.go:303` installs Barn's process loggers. `logging/logging.go:74-85` leaves the installed slog handler as the default after closing its JSON file. Cleanup should restore the previous default logger and standard logger configuration before closing that file.

`slog.SetDefault` can also change the standard logger's writer and flags. Saving them after installation captured Barn's writer and zero flags. `Setup` now saves both loggers' configuration before installation and restores the slog default before restoring the standard logger's writer and flags.

Cleanup detaches Barn's adapter before restoring a slog default that may itself use the standard logger. This prevents a concurrent standard log call from reentering the standard logger through Barn's adapter. The writer is restored again afterward because `slog.SetDefault` can replace it.

`go test ./logging -run '^TestSetupCleanupRestoresPreviousLoggers$' -count=1` reproduced the stale default, zero flags, and misrouted output before the fix. The same command returned `ok github.com/MongooseMoo/barn/logging` after the fix.
