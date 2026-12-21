package utils

import "testing"

func TestIsZhCNLanguage(t *testing.T) {
	for _, v := range []string{"zh_CN", "zh-cn", "zh", "zh_Hans", "zh-Hans-CN", "Chinese (Simplified, China)", "0804"} {
		if !IsZhCNLanguage(v) {
			t.Errorf("IsZhCNLanguage(%q) = false", v)
		}
	}
	for _, v := range []string{"zh_HK", "zh-TW", "fa_IR", "en_US", ""} {
		if IsZhCNLanguage(v) {
			t.Errorf("IsZhCNLanguage(%q) = true", v)
		}
	}
}
