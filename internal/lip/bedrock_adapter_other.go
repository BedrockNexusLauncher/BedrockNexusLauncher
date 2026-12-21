//go:build !windows

package lip

import (
	"os"
	"strings"
)

// detectsChinaUser reports whether the current session appears to be used
// from mainland China, based on time zone and locale settings.
func detectsChinaUser() bool {
	isTz := false
	if b, err := os.ReadFile("/etc/timezone"); err == nil {
		s := strings.ToLower(strings.TrimSpace(string(b)))
		if s == "asia/shanghai" || s == "asia/urumqi" {
			isTz = true
		}
	} else if p, err := os.Readlink("/etc/localtime"); err == nil {
		low := strings.ToLower(p)
		if strings.Contains(low, "asia/shanghai") || strings.Contains(low, "asia/urumqi") {
			isTz = true
		}
	}
	return isTz || envLocaleIsZhCN()
}
