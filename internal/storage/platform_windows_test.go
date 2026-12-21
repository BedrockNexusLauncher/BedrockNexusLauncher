//go:build windows

package storage

import (
	"io"

	"golang.org/x/sys/windows"
)

// jcdOpenJournalShared opens the migration journal for reading while the
// migration still holds it, the way the journal-capture test needs: the
// handle keeps the journal file readable after the migration deletes it.
func jcdOpenJournalShared(path string) (io.Closer, error) {
	p16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	// No FILE_SHARE_DELETE: the open handle keeps the journal from being
	// deleted at commit, so the test can read it afterwards.
	h, err := windows.CreateFile(p16, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	return handleCloser{h}, nil
}

type handleCloser struct{ h windows.Handle }

func (c handleCloser) Close() error { return windows.CloseHandle(c.h) }

// requireWindowsFS marks a test that relies on Windows filesystem
// semantics (an open file blocks renaming its directory, case-insensitive
// names, a held journal handle blocks deletion). It runs on Windows.
func requireWindowsFS(t interface{ Helper() }, reason string) { t.Helper() }
