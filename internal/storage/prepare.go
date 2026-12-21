package storage

import (
	"os"

	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/apppath"
)

// MigrateIfNeeded is the startup entry point: it decides the storage
// layout for this run, migrating the legacy layout
// (%APPDATA%\<exe name>) to the current one when it still holds data.
//
// Call it once, after the single-instance guard is held and before
// config.json is read (config.Load) or anything resolves a data path.
// The startup log may be opened before it: LogsDir is the same in both
// layouts.
//
// It never blocks launch. The returned error is for logging only:
//   - Outcome Migrated/Current: run on the current layout.
//   - Outcome Legacy: the migration could not complete (an instance is in
//     use, a custom data folder is offline, …); every change was undone
//     and apppath is in legacy mode, so the old layout stays usable. The
//     next start retries.
//   - Outcome Deferred: the current layout holds the user's data and
//     legacy data that appeared later could not be migrated this time;
//     run on the current layout, retry next start.
//
// Even the hard failures LeviLauncher treated as fatal (a journal that
// cannot be undone, another process's unfinished migration) fall back
// here: when a legacy directory with data exists, legacy mode is set so
// the launcher opens on the layout that holds the user's files instead of
// not opening at all. Nothing is deleted on any path.
func MigrateIfNeeded() (Outcome, error) {
	outcome, err := Prepare()
	if err != nil && outcome == Current && apppath.LegacyMode() == "" {
		// Prepare could not decide (undo/recovery failed, or another
		// process left a journal). Prefer the legacy layout when it still
		// holds data; otherwise stay on the current layout.
		if legacy := nextLegacyDir(nil); legacy != "" {
			if !currentHoldsData(legacy) {
				apppath.SetLegacyMode(legacy)
				return Legacy, err
			}
			return Deferred, err
		}
		if dir := apppath.LegacyDir(); dir != "" {
			if info, statErr := os.Stat(dir); statErr == nil && info.IsDir() && !currentHoldsData(dir) {
				// No pending data was detected (a half-undone migration may
				// have renamed it), but the legacy directory exists and the
				// current layout does not hold the user's data.
				apppath.SetLegacyMode(dir)
				return Legacy, err
			}
		}
	}
	return outcome, err
}
