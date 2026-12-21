package lip

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func useTempBedrockConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if content != "" {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	old := bedrockConfigPath
	bedrockConfigPath = func() string { return path }
	t.Cleanup(func() { bedrockConfigPath = old })
	return path
}

func TestBedrockGithubProxyOverrideRoundTripPreservesKeys(t *testing.T) {
	path := useTempBedrockConfig(t, `{"base_root":"D:\\Games","window_width":1280}`+"\n")
	if got := bedrockGithubProxyOverride(); got != "" {
		t.Fatalf("override = %q, want empty", got)
	}
	if err := bedrockSetGithubProxyOverride("https://gh-proxy.org/https://github.com"); err != nil {
		t.Fatal(err)
	}
	if got := bedrockGithubProxyOverride(); got != "https://gh-proxy.org/https://github.com" {
		t.Fatalf("override = %q", got)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"base_root"`, `"window_width"`, `"lip_github_proxy"`} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("config lost %s: %s", want, b)
		}
	}
	if err := bedrockSetGithubProxyOverride(""); err != nil {
		t.Fatal(err)
	}
	if got := bedrockGithubProxyOverride(); got != "" {
		t.Fatalf("override after clear = %q", got)
	}
}

func TestBedrockMirrorOverrideFromConfig(t *testing.T) {
	useTempBedrockConfig(t, `{"mirror_source_enabled":true}`)
	if !bedrockMirrorEnabled() {
		t.Fatal("mirror_source_enabled=true not honoured")
	}
	useTempBedrockConfig(t, `{"mirror_source_enabled":false}`)
	if bedrockMirrorEnabled() {
		t.Fatal("mirror_source_enabled=false not honoured")
	}
}

func TestBuiltInPackageManagerStatus(t *testing.T) {
	if !IsInstalled() || Install() != "" {
		t.Fatal("built-in package manager must report installed, Install() a no-op success")
	}
	st := CheckStatus()
	if !st.Installed || !st.UpToDate || st.CurrentVersion != BuiltInVersion || st.Path != "" {
		t.Fatalf("unexpected status: %+v", st)
	}
	if v, err := GetLatestVersion(); err != nil || v != BuiltInVersion {
		t.Fatalf("GetLatestVersion = %q, %v", v, err)
	}
}
