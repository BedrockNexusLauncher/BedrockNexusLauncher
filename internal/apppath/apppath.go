// Package apppath names every file and directory Bedrock Nexus owns. The
// layout and its naming rules are specified in README.md next to this file;
// a path the launcher writes is added there first.
//
// Layout (ported from LeviLauncher v1.1.0, adapted to Bedrock Nexus):
// settings in %APPDATA%\BedrockNexus, machine-local data (logs, accounts,
// WebView2, migration record) in %LOCALAPPDATA%\BedrockNexus, and the data
// root (instances, backups, cache) defaults to the local directory unless
// config.json's base_root names another folder. The legacy layout was
// %APPDATA%\<exe name>\ with lowercase subdirectories; internal/storage
// migrates it once, non-destructively, and SetLegacyMode keeps every getter
// on the legacy layout when that migration cannot complete.
//
// Directories are PascalCase, data files lowercase kebab-case. The getters
// only compute paths; EnsureDirs creates the fixed directories once at
// startup, and callers that write below a directory create it themselves.
// (InstallersDir, InstancesDir and VersionsDir keep their historical
// create-on-demand behaviour.)
package apppath

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	// AppDirName is the product directory below each known folder. It
	// matches the "BedrockNexus" folder Bedrock Nexus already used for its
	// single-instance token and temp data.
	AppDirName = "BedrockNexus"

	ConfigFileName = "config.json"

	LogsDirName        = "Logs"
	StartupLogFileName = "startup.log"
	AccountsDirName    = "Accounts"
	WebView2DirName    = "WebView2"

	InstancesDirName       = "Instances"
	BackupsDirName         = "Backups"
	WorldBackupsDirName    = "Worlds"
	InstanceBackupsDirName = "Instances"

	CacheDirName               = "Cache"
	InstallersDirName          = "Installers"
	UpdatesDirName             = "Updates"
	DownloadsDirName           = "Downloads"
	ImportsDirName             = "Imports"
	GDKPendingVersionsFileName = "gdk-pending-versions.json"
	GamertagsFileName          = "gamertags.json"

	// MigrationFileName records a completed migration from the legacy layout
	// (internal/storage); MigrationJournalFileName journals one in progress.
	MigrationFileName        = "storage-migration.json"
	MigrationJournalFileName = "storage-migration.journal"
	// MigrationLockFileName is locked while a process decides the layout
	// and, shared, for as long as it runs on it.
	MigrationLockFileName = "storage-migration.lock"

	// InstanceStateDirName holds the launcher's state inside an instance, as
	// .lip holds lip's. Bedrock Nexus instances keep their metadata in
	// version.json in the instance root (LegacyInstanceMetaFileName); the
	// state directory is recognised when present (see internal/versions).
	InstanceStateDirName  = ".bedrocknexus"
	InstanceMetaFileName  = "instance.json"
	InstanceIconFileName  = "icon.ico"
	InstanceAuthKeyMarker = "xbox-auth-key-v1"

	// SharedLeviInstanceStateDirName is the state directory LeviLauncher
	// v1.1.0 writes inside an instance. It is only ever read, so an instance
	// folder shared with LeviLauncher (or migrated by it) is still found.
	SharedLeviInstanceStateDirName = ".levilauncher"
)

// Names of the legacy layout, read by the migration and by legacy mode.
// These are the names Bedrock Nexus up to the pre-1.1.0-port releases used:
// %APPDATA%\<exe name>\ (default bedrocknexus.exe) with logs\, versions\,
// installers\, backups\worlds\, updates\, microsoft-account\ and
// user_gamertag_map.json inside it.
const (
	LegacyDefaultExeName  = "bedrocknexus.exe"
	LegacyLogsDirName     = "logs"
	LegacyAccountsDirName = "microsoft-account"
	LegacyWebViewDirName  = "EBWebView"
	LegacyVersionsDirName = "versions"
	LegacyBackupsDirName  = "backups"
	// LegacyEraABackupDirName is where very old launchers kept world
	// backups, <data root>\backup\worlds.
	LegacyEraABackupDirName      = "backup"
	LegacyWorldBackupsDirName    = "worlds"
	LegacyInstanceBackupsDirName = "instances"
	LegacyInstallersDirName      = "installers"
	LegacyUpdatesDirName         = "updates"
	LegacyGDKPendingFileName     = "gdk_pending_versions.json"
	LegacyGamertagsFileName      = "user_gamertag_map.json"
	LegacyInstanceMetaFileName   = "version.json"
	LegacyInstanceIconFileName   = "LargeLogo.ico"
	// LegacyInstanceAuthKeyMarker is the marker internal/uwp writes in the
	// instance root today; it keeps its historical name.
	LegacyInstanceAuthKeyMarker = ".levilauncher-xbox-auth-key-v1"

	// LegacyMigratedConfigFileName is the legacy config.json once migrated,
	// renamed in place so that the legacy directory no longer holds data to
	// migrate.
	LegacyMigratedConfigFileName = "config.migrated.json"
)

var (
	BaseRootOverrideProvider func() string

	mu               sync.RWMutex
	baseRootOverride string
	// legacyDir is set when the launcher runs on the legacy layout because
	// the migration could not complete (see internal/storage).
	legacyDir string
)

func SetBaseRootOverride(path string) {
	mu.Lock()
	baseRootOverride = path
	mu.Unlock()
}

// SetLegacyMode makes every getter return the legacy layout rooted at dir,
// %APPDATA%\<exe name>. An empty dir restores the current layout.
func SetLegacyMode(dir string) {
	mu.Lock()
	legacyDir = strings.TrimSpace(dir)
	mu.Unlock()
}

// LegacyMode returns the legacy directory the launcher runs on, or "".
func LegacyMode() string {
	mu.RLock()
	defer mu.RUnlock()
	return legacyDir
}

func LauncherDir() string {
	exe, err := os.Executable()
	if err != nil {
		cwd, _ := os.Getwd()
		return cwd
	}
	return filepath.Dir(exe)
}

// AppData is the roaming application data folder (FOLDERID_RoamingAppData).
func AppData() string {
	if v := roamingAppData(); strings.TrimSpace(v) != "" {
		return v
	}
	if v, _ := os.UserCacheDir(); strings.TrimSpace(v) != "" {
		return v
	}
	return LauncherDir()
}

// LocalAppData is the local application data folder (FOLDERID_LocalAppData).
func LocalAppData() string {
	if v := localAppData(); strings.TrimSpace(v) != "" {
		return v
	}
	return AppData()
}

// LegacyDir is the directory of the legacy layout: %APPDATA%\<exe name>, the
// exe name lowercased, as WebView2 also used it for its user data.
func LegacyDir() string {
	exeName := LegacyDefaultExeName
	if exe, err := os.Executable(); err == nil {
		if base := strings.TrimSpace(filepath.Base(exe)); base != "" {
			exeName = strings.ToLower(base)
		}
	}
	return filepath.Join(AppData(), exeName)
}

// executableStorageRoot is the pre-migration storage root (the legacy
// directory); kept for the historical internal name.
func executableStorageRoot() string { return LegacyDir() }

// ConfigDir holds config.json: %APPDATA%\BedrockNexus, small and roamable.
func ConfigDir() string {
	if d := LegacyMode(); d != "" {
		return d
	}
	return filepath.Join(AppData(), AppDirName)
}

func ConfigPath() string { return filepath.Join(ConfigDir(), ConfigFileName) }

// LocalDir holds what belongs to this machine: %LOCALAPPDATA%\BedrockNexus.
// It is also the default data root.
func LocalDir() string {
	return filepath.Join(LocalAppData(), AppDirName)
}

// LogsDir is LocalDir\Logs, also in legacy mode: the log is opened before the
// migration decides the layout.
func LogsDir() string { return filepath.Join(LocalDir(), LogsDirName) }

func StartupLogPath() string { return filepath.Join(LogsDir(), StartupLogFileName) }

// AccountsDir holds the DPAPI-protected Microsoft account and device records.
func AccountsDir() string {
	if d := LegacyMode(); d != "" {
		return filepath.Join(d, LegacyAccountsDirName)
	}
	return filepath.Join(LocalDir(), AccountsDirName)
}

// WebView2Dir is the WebView2 user data folder; WebView2 creates EBWebView
// below it.
func WebView2Dir() string {
	if d := LegacyMode(); d != "" {
		return d
	}
	return filepath.Join(LocalDir(), WebView2DirName)
}

// MigrationPath and MigrationJournalPath are in LocalDir, which the
// migration never moves.
func MigrationPath() string        { return filepath.Join(LocalDir(), MigrationFileName) }
func MigrationJournalPath() string { return filepath.Join(LocalDir(), MigrationJournalFileName) }
func MigrationLockPath() string    { return filepath.Join(LocalDir(), MigrationLockFileName) }

// DefaultBaseRoot is the data root when config.json names none.
func DefaultBaseRoot() string {
	if d := LegacyMode(); d != "" {
		return d
	}
	return LocalDir()
}

// BaseRoot is the data root: config.json's base_root, or DefaultBaseRoot.
func BaseRoot() string {
	mu.RLock()
	override := strings.TrimSpace(baseRootOverride)
	mu.RUnlock()
	if override != "" {
		return override
	}
	if BaseRootOverrideProvider != nil {
		if v := strings.TrimSpace(BaseRootOverrideProvider()); v != "" {
			return v
		}
	}
	return DefaultBaseRoot()
}

func ensure(dir string) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

// InstancesDir holds one directory per game instance, created on demand.
func InstancesDir() (string, error) {
	name := InstancesDirName
	if LegacyMode() != "" {
		name = LegacyVersionsDirName
	}
	return ensure(filepath.Join(BaseRoot(), name))
}

// VersionsDir is the historical Bedrock Nexus name for InstancesDir
// (<BaseRoot>\versions in the legacy layout, <BaseRoot>\Instances now).
// Existing callers keep working unchanged across the migration.
func VersionsDir() (string, error) { return InstancesDir() }

// BackupsDir is <BaseRoot>\Backups; Windows paths ignore case, so it is also
// the legacy backups directory.
func BackupsDir() string { return filepath.Join(BaseRoot(), BackupsDirName) }

func WorldBackupsDir() string { return filepath.Join(BackupsDir(), WorldBackupsDirName) }

func InstanceBackupsDir() string { return filepath.Join(BackupsDir(), InstanceBackupsDirName) }

// CacheDir holds what can be deleted at any time without losing anything.
func CacheDir() string { return filepath.Join(BaseRoot(), CacheDirName) }

// InstallersDir holds downloaded game packages and redistributables.
func InstallersDir() (string, error) {
	if LegacyMode() != "" {
		return ensure(filepath.Join(BaseRoot(), LegacyInstallersDirName))
	}
	return ensure(filepath.Join(CacheDir(), InstallersDirName))
}

// UpdatesDir holds a downloaded launcher update until it is installed.
func UpdatesDir() string {
	if LegacyMode() != "" {
		return filepath.Join(BaseRoot(), LegacyUpdatesDirName)
	}
	return filepath.Join(CacheDir(), UpdatesDirName)
}

// DownloadsDir holds files downloaded for an import, removed once imported.
func DownloadsDir() string { return filepath.Join(CacheDir(), DownloadsDirName) }

// ImportsDir holds files the frontend hands over for an import.
func ImportsDir() string { return filepath.Join(CacheDir(), ImportsDirName) }

func GDKPendingVersionsPath() string {
	if d := LegacyMode(); d != "" {
		return filepath.Join(d, LegacyGDKPendingFileName)
	}
	return filepath.Join(CacheDir(), GDKPendingVersionsFileName)
}

func GamertagsPath() string {
	if d := LegacyMode(); d != "" {
		return filepath.Join(d, LegacyGamertagsFileName)
	}
	return filepath.Join(CacheDir(), GamertagsFileName)
}

// InstanceStateDir is <instance>\.bedrocknexus.
func InstanceStateDir(instanceDir string) string {
	return filepath.Join(instanceDir, InstanceStateDirName)
}

// EnsureDirs creates the fixed directories of the layout.
func EnsureDirs() error {
	for _, dir := range []string{ConfigDir(), LocalDir(), LogsDir(), AccountsDir(), WebView2Dir(), BaseRoot()} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return nil
}

func MinecraftData(isPreview bool) string {
	suffix := "Minecraft Bedrock"
	if isPreview {
		suffix = "Minecraft Bedrock Preview"
	}
	return filepath.Join(AppData(), suffix)
}
