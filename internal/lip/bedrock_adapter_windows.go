//go:build windows

package lip

import (
	"strings"

	winreg "golang.org/x/sys/windows/registry"
)

// detectsChinaUser reports whether the current session appears to be used
// from mainland China, based on time zone and locale settings. Ported from
// Bedrock's old external-lip installer (LeviLauncher v1.1.0 requires both
// signals; Bedrock historically used either, which is preserved).
func detectsChinaUser() bool {
	return isWindowsTimeZoneChina() || isWindowsLocaleZhCN()
}

func isWindowsTimeZoneChina() bool {
	k, err := winreg.OpenKey(winreg.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\TimeZoneInformation`, winreg.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()

	for _, field := range []string{"TimeZoneKeyName", "StandardName"} {
		if val, _, err := k.GetStringValue(field); err == nil {
			if strings.EqualFold(strings.TrimSpace(val), "China Standard Time") {
				return true
			}
		}
	}
	return false
}

func isWindowsLocaleZhCN() bool {
	k, err := winreg.OpenKey(winreg.CURRENT_USER, `Control Panel\International`, winreg.QUERY_VALUE)
	if err == nil {
		defer k.Close()
		for _, field := range []string{"LocaleName", "Locale", "sLanguage"} {
			if val, _, err := k.GetStringValue(field); err == nil && isZhCnLocaleValue(val) {
				return true
			}
		}
	}
	return envLocaleIsZhCN()
}
