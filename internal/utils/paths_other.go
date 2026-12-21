//go:build !windows

package utils

import (
	"path/filepath"
	"strings"
)

// NormalizeWindowsPath normalizes case, separators and Windows namespace
// prefixes for path comparisons without accessing the filesystem. The
// Windows build is in paths_windows.go; this is the same normalization for
// other platforms (used by tests), where filepath.Clean keeps the native
// separator.
func NormalizeWindowsPath(path string) string {
	s := strings.TrimSpace(path)
	if s == "" {
		return ""
	}
	s = strings.ToLower(s)
	if strings.HasPrefix(s, `\\?\`) || strings.HasPrefix(s, `\??\`) {
		s = s[4:]
		if strings.HasPrefix(s, `unc\`) {
			s = `\\` + strings.TrimPrefix(s, `unc\`)
		}
	}
	// Windows paths spell separators with backslashes; treat them as
	// separators here too so comparisons match the Windows build.
	s = strings.ReplaceAll(s, `\`, "/")
	return filepath.Clean(s)
}

// CanonicalWindowsPath resolves symlinks where possible, then normalizes.
// See paths_windows.go for the Windows behaviour.
func CanonicalWindowsPath(path string) string {
	s := strings.TrimSpace(path)
	if s == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(s); err == nil {
		s = resolved
	}
	return NormalizeWindowsPath(s)
}
