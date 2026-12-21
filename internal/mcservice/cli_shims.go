package mcservice

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/config"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/registry"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/storage"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/utils"
	winreg "golang.org/x/sys/windows/registry"
)

// Additive helpers for the CLI (ported from LeviLauncher v1.1.0
// internal/mcservice). Existing Bedrock signatures are unchanged.

// GetGameLaunchBehavior returns the configured on-game-launch behaviour.
func GetGameLaunchBehavior() string { return config.GetOnGameLaunch() }

// SetGameLaunchBehavior persists the on-game-launch behaviour.
func SetGameLaunchBehavior(behavior string) string {
	switch behavior {
	case config.OnGameLaunchMinimize, config.OnGameLaunchHide, config.OnGameLaunchClose, config.OnGameLaunchKeep:
	default:
		return "ERR_INVALID_PARAM"
	}
	if err := config.Update(func(c *config.AppConfig) { c.OnGameLaunch = behavior }); err != nil {
		return "ERR_WRITE_FILE"
	}
	return ""
}

// GetGameExitBehavior returns the configured on-game-exit behaviour.
func GetGameExitBehavior() string { return config.GetOnGameExit() }

// SetGameExitBehavior persists the on-game-exit behaviour.
func SetGameExitBehavior(behavior string) string {
	switch behavior {
	case config.OnGameExitReopen, config.OnGameExitKeep, config.OnGameExitClose:
	default:
		return "ERR_INVALID_PARAM"
	}
	if err := config.Update(func(c *config.AppConfig) { c.OnGameExit = behavior }); err != nil {
		return "ERR_WRITE_FILE"
	}
	return ""
}

// GetMinimizeToTray reports the minimize-to-tray setting.
func GetMinimizeToTray() bool { return config.GetMinimizeToTray() }

// SetMinimizeToTray persists the minimize-to-tray setting.
func SetMinimizeToTray(enable bool) string {
	if err := config.Update(func(c *config.AppConfig) { c.MinimizeToTray = enable }); err != nil {
		return "ERR_WRITE_FILE"
	}
	return ""
}

// ShortcutFileName is the file name CreateDesktopShortcut gives the desktop
// shortcut of an instance: "Minecraft - <sanitized name>.lnk".
func ShortcutFileName(name string) string {
	safe := strings.Map(func(r rune) rune {
		switch r {
		case '<', '>', ':', '"', '/', '\\', '|', '?', '*':
			return '_'
		}
		if r < 32 {
			return '_'
		}
		return r
	}, strings.TrimSpace(name))
	safe = strings.TrimRight(strings.TrimSpace(safe), ". ")
	if safe == "" {
		safe = "Minecraft"
	}
	return "Minecraft - " + safe + ".lnk"
}

// userDesktopDir mirrors the desktop lookup CreateDesktopShortcut uses
// (User Shell Folders first, then the usual profile locations), returning
// the first candidate that exists.
func userDesktopDir() string {
	var candidates []string
	add := func(p string) {
		if p = strings.TrimSpace(p); p != "" {
			candidates = append(candidates, filepath.Clean(p))
		}
	}
	if k, err := winreg.OpenKey(winreg.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Explorer\User Shell Folders`,
		winreg.QUERY_VALUE); err == nil {
		raw, typ, err := k.GetStringValue("Desktop")
		_ = k.Close()
		if err == nil {
			raw = strings.TrimSpace(raw)
			if typ == winreg.EXPAND_SZ || strings.Contains(raw, "%") {
				if expanded, err := winreg.ExpandString(raw); err == nil {
					raw = strings.TrimSpace(expanded)
				} else {
					raw = strings.TrimSpace(os.ExpandEnv(raw))
				}
			}
			add(raw)
		}
	}
	if home := strings.TrimSpace(os.Getenv("USERPROFILE")); home != "" {
		add(filepath.Join(home, "Desktop"))
		add(filepath.Join(home, "OneDrive", "Desktop"))
	}
	for _, k := range []string{"OneDrive", "OneDriveConsumer", "OneDriveCommercial"} {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			add(filepath.Join(v, "Desktop"))
		}
	}
	if pub := strings.TrimSpace(os.Getenv("PUBLIC")); pub != "" {
		add(filepath.Join(pub, "Desktop"))
	}
	seen := map[string]struct{}{}
	for _, p := range candidates {
		norm := strings.ToLower(p)
		if _, ok := seen[norm]; ok {
			continue
		}
		seen[norm] = struct{}{}
		if fi, err := os.Stat(p); err == nil && fi.IsDir() {
			return p
		}
	}
	return ""
}

// DesktopShortcutPath is where CreateDesktopShortcut writes the shortcut of
// an instance, "" when the desktop folder cannot be found. The file may not
// exist.
func DesktopShortcutPath(name string) string {
	desktop := userDesktopDir()
	if desktop == "" || strings.TrimSpace(name) == "" {
		return ""
	}
	return filepath.Join(desktop, ShortcutFileName(name))
}

// RegisteredPackageLocations returns the canonical install locations of the
// registered Minecraft release and preview packages, "" for a channel with
// no registered package.
func RegisteredPackageLocations() (release, preview string) {
	getLoc := func(name string) string {
		if info, e := registry.GetAppxInfo(name); e == nil && info != nil {
			return utils.CanonicalWindowsPath(storage.TranslateLegacyPath(info.InstallLocation))
		}
		return ""
	}
	// Each lookup starts PowerShell; run them side by side.
	done := make(chan struct{})
	go func() {
		defer close(done)
		preview = getLoc("Microsoft.MinecraftWindowsBeta")
	}()
	release = getLoc("MICROSOFT.MINECRAFTUWP")
	<-done
	return release, preview
}
