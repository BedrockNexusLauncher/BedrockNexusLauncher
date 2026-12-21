//go:build !windows

package downloader

import (
	"os"
	"syscall"
)

// lockDownload takes an exclusive lock file next to dest so two processes do
// not write the same partial file.
func lockDownload(dest string) (func(), error) {
	f, err := os.OpenFile(dest+".lock", os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, ErrBusy
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
		_ = os.Remove(dest + ".lock")
	}, nil
}
