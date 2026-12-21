package config

// Window behaviour around a game session and the CLI default instance,
// ported from LeviLauncher v1.1.0 (internal/config). Additive: existing
// config.json files simply lack the new keys.

const (
	OnGameLaunchMinimize = "minimize"
	OnGameLaunchHide     = "hide"
	OnGameLaunchClose    = "close"
	OnGameLaunchKeep     = "keep"

	OnGameExitReopen = "reopen"
	OnGameExitKeep   = "keep"
	OnGameExitClose  = "close"
)

// GetOnGameLaunch returns the configured on-game-launch behaviour,
// defaulting to minimize.
func GetOnGameLaunch() string {
	c, _ := Load()
	if c.OnGameLaunch == "" {
		return OnGameLaunchMinimize
	}
	return c.OnGameLaunch
}

// GetOnGameExit returns the configured on-game-exit behaviour,
// defaulting to reopen.
func GetOnGameExit() string {
	c, _ := Load()
	if c.OnGameExit == "" {
		return OnGameExitReopen
	}
	return c.OnGameExit
}

// GetMinimizeToTray reports whether closing/minimising the window goes
// to the tray.
func GetMinimizeToTray() bool {
	c, _ := Load()
	return c.MinimizeToTray
}

// GetCurrentInstance returns the CLI default instance name ("" if unset).
func GetCurrentInstance() string {
	c, _ := Load()
	return c.CurrentInstance
}

// SetCurrentInstance persists the CLI default instance name.
func SetCurrentInstance(name string) error {
	return Update(func(c *AppConfig) { c.CurrentInstance = name })
}
