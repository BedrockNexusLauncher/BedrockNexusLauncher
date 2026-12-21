//go:build !windows

package cli

import "os"

// Non-Windows stubs so the package (and its tests) build off Windows; the
// shipped program is Windows-only and uses console_windows.go.

func setupConsole() {}

func isConsole(f *os.File) bool {
	if f == nil {
		return false
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

func consoleWidth() int { return 0 }

// GUIRunning reports whether a launcher window is running. Off Windows
// there is no single-instance mutex to probe.
func GUIRunning() bool { return false }
