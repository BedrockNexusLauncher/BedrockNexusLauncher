package config

import "testing"

func TestCompleteGithubProxyOldForm(t *testing.T) {
	cases := map[string]string{
		"https://gh-proxy.org":                    "https://gh-proxy.org/https://github.com",
		"https://gh-proxy.org/":                   "https://gh-proxy.org/https://github.com",
		"https://cdn.gh-proxy.org":                "https://cdn.gh-proxy.org/https://github.com",
		"https://ghproxy.vip":                     "https://ghproxy.vip/https://github.com",
		"https://gh.bibk.top":                     "https://gh.bibk.top/https://github.com",
		"https://gh-proxy.org/https://github.com": "https://gh-proxy.org/https://github.com",
		"https://example.com":                     "https://example.com",
		"https://gh-proxy.org/some/path":          "https://gh-proxy.org/some/path",
		"":                                        "",
	}
	for in, want := range cases {
		if got := CompleteGithubProxy(in); got != want {
			t.Errorf("CompleteGithubProxy(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormalizeGithubProxy(t *testing.T) {
	if got, err := NormalizeGithubProxy("  https://gh-proxy.org/ "); err != nil || got != DefaultGithubProxy {
		t.Errorf("bare old form = %q, %v", got, err)
	}
	if got, err := NormalizeGithubProxy(""); err != nil || got != DefaultGithubProxy {
		t.Errorf("empty = %q, %v", got, err)
	}
	for _, bad := range []string{"gh-proxy.org", "ftp://gh-proxy.org", "://x"} {
		if _, err := NormalizeGithubProxy(bad); err == nil {
			t.Errorf("NormalizeGithubProxy(%q) accepted", bad)
		}
	}
}

func TestMirrorOffByDefaultAndApplyProxy(t *testing.T) {
	configMutex.Lock()
	cachedConfig, isLoaded = AppConfig{}, true
	configMutex.Unlock()
	t.Cleanup(func() {
		configMutex.Lock()
		cachedConfig, isLoaded = AppConfig{}, false
		configMutex.Unlock()
	})
	if IsMirrorEnabled() || EffectiveGithubProxy() != "" {
		t.Fatal("mirrors must be off by default")
	}
	raw := "https://raw.githubusercontent.com/LiteLDev/levilamina-client-version-db/refs/heads/main/v2/version-db.json"
	if got := ApplyGithubProxy(raw); got != raw {
		t.Fatalf("direct URL rewritten while mirrors off: %q", got)
	}
	on := true
	configMutex.Lock()
	cachedConfig.MirrorSourceEnabled = &on
	configMutex.Unlock()
	want := "https://gh-proxy.org/https://github.com/LiteLDev/levilamina-client-version-db/raw/refs/heads/main/v2/version-db.json"
	if got := ApplyGithubProxy(raw); got != want {
		t.Errorf("ApplyGithubProxy(raw) = %q, want %q", got, want)
	}
	if got := ApplyGithubProxy("https://github.com/LiteLDev/LeviLamina/releases"); got != "https://gh-proxy.org/https://github.com/LiteLDev/LeviLamina/releases" {
		t.Errorf("ApplyGithubProxy(github) = %q", got)
	}
	if got := ApplyGithubProxy("https://example.com/x"); got != "https://example.com/x" {
		t.Errorf("non-GitHub URL rewritten: %q", got)
	}
	// A configured old-form proxy wins over the default.
	configMutex.Lock()
	cachedConfig.LipGithubProxy = "https://gh.bibk.top"
	configMutex.Unlock()
	if got := EffectiveGithubProxy(); got != "https://gh.bibk.top/https://github.com" {
		t.Errorf("configured old form = %q", got)
	}
}
