package utils

import (
	"strings"

	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/config"
)

// IsMirrorEnabled reports whether mirror sources may be used. In Bedrock
// Nexus mirrors are OFF by default and only an explicit user switch in
// Settings turns them on (no timezone/locale auto-detection).
func IsMirrorEnabled() bool {
	return config.IsMirrorEnabled()
}

// IsZhCNLanguage recognises Simplified-Chinese UI language tags in every
// form the frontend and OS produce — notably "zh_CN" (the launcher's own
// locale id), which a plain "zh-cn" prefix check misses.
func IsZhCNLanguage(v string) bool {
	s := strings.ToLower(strings.TrimSpace(v))
	if s == "" {
		return false
	}
	s = strings.ReplaceAll(s, "_", "-")
	s = strings.TrimPrefix(s, "0x")
	if strings.HasPrefix(s, "zh-cn") || s == "zh" || s == "zh-hans" || strings.HasPrefix(s, "zh-hans-") {
		return true
	}
	if strings.Contains(s, "chinese (simplified") {
		return true
	}
	return s == "804" || s == "0804" || s == "00000804"
}
