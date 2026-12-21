package lip

// Bedrock Nexus adapters: the built-in package manager needs a launcher
// GitHub-proxy override and a mirror switch, which Bedrock's internal/config
// and internal/utils do not expose yet (LeviLauncher v1.1.0 has
// config.GetLipGithubProxyOverride / config.Update and
// utils.IsMirrorEnabled). Until the coordinator adds those, they live here:
//
//   - the proxy override is the "lip_github_proxy" key of Bedrock's
//     config.json, read and written preserving every other key, so the
//     future config.AppConfig.LipGithubProxy field (same JSON key) picks
//     the value up unchanged;
//   - the mirror switch is the China-user detection Bedrock's old external
//     lip installer used (time zone + locale), with an optional
//     "mirror_source_enabled" boolean in config.json taking precedence.
//
// This file also carries the compatibility surface for Bedrock's existing
// root bindings (main.go / minecraft.go, not edited by this port): the
// package manager is built in now, so there is nothing to download or
// install and the old status calls report the built-in engine.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/apppath"
	json "github.com/goccy/go-json"
)

// BuiltInVersion is the lip protocol version the built-in engine follows
// (internal/lipcore tracks lip v0.40.0).
const BuiltInVersion = "0.40.0"

// Status is the package-manager status handed to the existing GUI bindings.
// Path is empty: there is no external lip executable anymore.
type Status struct {
	Path           string `json:"path"`
	Installed      bool   `json:"installed"`
	UpToDate       bool   `json:"upToDate"`
	CurrentVersion string `json:"currentVersion"`
	LatestVersion  string `json:"latestVersion"`
	Error          string `json:"error"`
}

// IsInstalled reports whether the package manager is available. It is built
// into Bedrock Nexus, so it always is; no .NET runtime or @levimc/lip
// download is involved anymore.
func IsInstalled() bool { return true }

// Install is kept for the existing GUI binding. The package manager is
// built in, so there is nothing to install; it always succeeds ("").
func Install() string { return "" }

// GetVersion returns the built-in engine's lip protocol version.
func GetVersion() string { return BuiltInVersion }

// GetLatestVersion returns the built-in engine's version: updates ship with
// Bedrock Nexus itself, so it is always the current one.
func GetLatestVersion() (string, error) { return BuiltInVersion, nil }

// CheckStatus reports the built-in package manager as installed and current.
func CheckStatus() Status {
	return Status{
		Installed:      true,
		UpToDate:       true,
		CurrentVersion: BuiltInVersion,
		LatestVersion:  BuiltInVersion,
	}
}

// MirrorEnabled reports whether GitHub mirrors should be used (the mirror
// switch: config override, else China-user detection).
func MirrorEnabled() bool { return mirrorEnabled() }

// Deprecated daemon-era aliases, kept so any not-yet-migrated caller keeps
// compiling. New code uses InstallPackages / UpdatePackages /
// UninstallPackages / ListPackageStates / GetPackageInstallState /
// IsPackageExplicitlyInstalled directly; there is no daemon anymore.
func InstallPackagesViaDaemon(ctx context.Context, workDir string, packages []string) error {
	return InstallPackages(ctx, workDir, packages)
}

func UpdatePackagesViaDaemon(ctx context.Context, workDir string, packages []string) error {
	return UpdatePackages(ctx, workDir, packages)
}

func UninstallPackagesViaDaemon(ctx context.Context, workDir string, packages []string, noDependencies bool) error {
	return UninstallPackages(ctx, workDir, packages, noDependencies)
}

func ListPackageStatesViaDaemon(ctx context.Context, workDir string) (map[string]PackageInstallState, error) {
	return ListPackageStates(ctx, workDir)
}

func GetPackageInstallStateViaDaemon(ctx context.Context, workDir string, packageRef string) (PackageInstallState, error) {
	return GetPackageInstallState(ctx, workDir, packageRef)
}

func IsPackageExplicitlyInstalledViaDaemon(ctx context.Context, workDir string, packageRef string) (bool, error) {
	return IsPackageExplicitlyInstalled(ctx, workDir, packageRef)
}

// --- config.json keys ----------------------------------------------------

const (
	configKeyLipGithubProxy    = "lip_github_proxy"
	configKeyMirrorSourceOnOff = "mirror_source_enabled"
)

var bedrockConfigMu sync.Mutex

// bedrockConfigPath is Bedrock's config.json; replaced in tests.
var bedrockConfigPath = apppath.ConfigPath

func readBedrockConfigMap() map[string]any {
	b, err := os.ReadFile(bedrockConfigPath())
	if err != nil {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil
	}
	return m
}

// bedrockGithubProxyOverride is the user-configured lip GitHub proxy from
// config.json ("" when unset).
func bedrockGithubProxyOverride() string {
	m := readBedrockConfigMap()
	if m == nil {
		return ""
	}
	if v, ok := m[configKeyLipGithubProxy].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

// bedrockSetGithubProxyOverride persists the proxy override into
// config.json, preserving every other key. The write is atomic (temp file
// + rename in the same directory).
func bedrockSetGithubProxyOverride(value string) error {
	bedrockConfigMu.Lock()
	defer bedrockConfigMu.Unlock()

	path := bedrockConfigPath()
	m := readBedrockConfigMap()
	if m == nil {
		m = map[string]any{}
	}
	if strings.TrimSpace(value) == "" {
		delete(m, configKeyLipGithubProxy)
	} else {
		m[configKeyLipGithubProxy] = value
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".config-*.json.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

// bedrockMirrorEnabled is the mirror switch: an explicit
// "mirror_source_enabled" boolean in config.json wins, otherwise the
// China-user detection decides (as Bedrock's old lip installer did).
func bedrockMirrorEnabled() bool {
	if m := readBedrockConfigMap(); m != nil {
		if v, ok := m[configKeyMirrorSourceOnOff].(bool); ok {
			return v
		}
	}
	return detectsChinaUser()
}

func isZhCnLocaleValue(v string) bool {
	s := strings.ToLower(strings.TrimSpace(v))
	if s == "" {
		return false
	}
	s = strings.ReplaceAll(s, "_", "-")
	s = strings.TrimPrefix(s, "0x")
	if strings.HasPrefix(s, "zh-cn") || s == "zh" || s == "zh-hans" {
		return true
	}
	if strings.Contains(s, "chinese (simplified") {
		return true
	}
	return s == "804" || s == "0804" || s == "00000804"
}

func envLocaleIsZhCN() bool {
	for _, key := range []string{"LANG", "LANGUAGE", "LC_ALL", "LC_MESSAGES"} {
		if isZhCnLocaleValue(os.Getenv(key)) {
			return true
		}
	}
	return false
}
