//go:build !windows

package instancebackup

import "syscall"

// freeBytes returns free bytes available to unprivileged users on the
// volume holding path.
func freeBytes(path string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, err
	}
	return st.Bavail * uint64(st.Bsize), nil
}
