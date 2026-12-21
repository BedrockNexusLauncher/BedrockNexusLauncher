//go:build !windows

package storage

import (
	"io"
	"os"
)

// jcdOpenJournalShared opens the migration journal for reading while the
// migration still holds it. On POSIX an open file stays readable after it
// is unlinked, which is all the journal-capture test needs.
func jcdOpenJournalShared(path string) (io.Closer, error) {
	return os.Open(path)
}

// requireWindowsFS marks a test that relies on Windows filesystem
// semantics (an open file blocks renaming its directory, case-insensitive
// names, a held journal handle blocks deletion). Those semantics do not
// exist on POSIX, so the test is skipped here and runs on Windows.
func requireWindowsFS(t interface {
	Helper()
	Skipf(format string, args ...any)
}, reason string) {
	t.Helper()
	t.Skipf("requires Windows filesystem semantics: %s", reason)
}
