package versions

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	json "github.com/goccy/go-json"

	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/apppath"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/fsx"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/utils"
)

var _ = reflect.TypeOf(VersionMeta{})
var _ = reflect.TypeOf(metaFileName)

type VersionMeta struct {
	Name                       string    `json:"name"        `
	GameVersion                string    `json:"gameVersion"`
	Type                       string    `json:"type"       `
	PackageType                string    `json:"packageType"`
	EnableIsolation            bool      `json:"enableIsolation"`
	EnableConsole              bool      `json:"enableConsole"`
	EnableEditorMode           bool      `json:"enableEditorMode"`
	EnableRenderDragon         bool      `json:"enableRenderDragon"`
	EnableCtrlRReloadResources bool      `json:"enableCtrlRReloadResources"`
	LaunchArgs                 string    `json:"launchArgs"`
	EnvVars                    string    `json:"envVars"`
	CreatedAt                  time.Time `json:"createdAt"`
	Registered                 bool      `json:"registered,omitempty"`
}

// metaFileName is the Bedrock Nexus instance metadata file, in the instance
// root. It stays there across the storage-layout migration (unlike
// LeviLauncher v1.1.0, which moved it to .levilauncher\instance.json):
// Bedrock Nexus tooling and older releases read version.json directly.
const metaFileName = apppath.LegacyInstanceMetaFileName

func metaPath(versionDir string) string { return filepath.Join(versionDir, metaFileName) }

// stateMetaPaths are the instance.json locations recognised on read:
// .bedrocknexus\instance.json, and .levilauncher\instance.json for an
// instance folder shared with (or migrated by) LeviLauncher.
func stateMetaPaths(versionDir string) []string {
	return []string{
		filepath.Join(apppath.InstanceStateDir(versionDir), apppath.InstanceMetaFileName),
		filepath.Join(versionDir, apppath.SharedLeviInstanceStateDirName, apppath.InstanceMetaFileName),
	}
}

// DetectPackageType also recognizes imported loose UWP folders. GDK
// registration generates an AppxManifest too, so MicrosoftGame.config takes
// precedence. (Ported from LeviLauncher v1.1.0 internal/versions/meta.go;
// the Oct port brought the PackageType constants and NormalizePackageType
// to uwp_package.go but not this detector.)
func DetectPackageType(versionDir string, meta VersionMeta) string {
	if strings.TrimSpace(meta.PackageType) != "" {
		return NormalizePackageType(meta.PackageType)
	}
	if _, err := os.Stat(filepath.Join(versionDir, "MicrosoftGame.config")); err == nil {
		return PackageTypeGDK
	}
	if _, err := os.Stat(filepath.Join(versionDir, "AppxManifest.xml")); err == nil {
		return PackageTypeUWP
	}
	return PackageTypeGDK
}

// HasMeta reports whether versionDir holds instance metadata in any of the
// recognised locations.
func HasMeta(versionDir string) bool {
	if utils.FileExists(metaPath(versionDir)) {
		return true
	}
	for _, p := range stateMetaPaths(versionDir) {
		if utils.FileExists(p) {
			return true
		}
	}
	return false
}

// readMetaBytes reads the newest instance metadata. version.json is the
// Bedrock Nexus file; a state-directory instance.json is used only when it
// exists and is at least as new (another launcher changed the instance
// since; instance.json wins a tie, as in LeviLauncher), or when
// version.json is missing. Nothing is moved or deleted: the storage
// migration is non-destructive and instance files stay where they are.
func readMetaBytes(versionDir string) ([]byte, error) {
	best := metaPath(versionDir)
	bestInfo, bestErr := os.Stat(best)
	for _, p := range stateMetaPaths(versionDir) {
		info, err := os.Stat(p)
		if err != nil {
			continue
		}
		if bestErr != nil || !info.ModTime().Before(bestInfo.ModTime()) {
			best, bestInfo, bestErr = p, info, nil
		}
	}
	return os.ReadFile(best)
}

// WriteMeta writes version.json in the instance root (atomically). A
// state-directory instance.json that already exists is kept in step with
// it, so a shared LeviLauncher folder does not go stale; none is created.
func WriteMeta(versionDir string, meta VersionMeta) error {
	if !utils.DirExists(versionDir) {
		if err := os.MkdirAll(versionDir, 0755); err != nil {
			return err
		}
	}
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := fsx.WriteFileAtomic(metaPath(versionDir), data, 0o644); err != nil {
		return err
	}
	for _, p := range stateMetaPaths(versionDir) {
		if utils.FileExists(p) {
			if err := fsx.WriteFileAtomic(p, data, 0o644); err != nil {
				return err
			}
		}
	}
	return nil
}

func ReadMeta(versionDir string) (VersionMeta, error) {
	var m VersionMeta
	data, err := readMetaBytes(versionDir)
	if err != nil {
		return m, err
	}
	// Metadata edited by hand may start with a UTF-8 byte order mark.
	if err := json.Unmarshal(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")), &m); err != nil {
		return m, err
	}
	return m, nil
}

func ScanVersions(versionsRoot string) ([]VersionMeta, error) {
	entries, err := os.ReadDir(versionsRoot)
	if err != nil {
		return nil, err
	}
	var out []VersionMeta
	for _, e := range entries {
		dir := filepath.Join(versionsRoot, e.Name())
		// A version folder may be a junction into an external game
		// directory, which os.ReadDir reports as not-a-dir.
		if !e.IsDir() && !utils.ResolvesToDir(dir) {
			continue
		}
		m, err := ReadMeta(dir)
		if err != nil {
			continue
		}
		// The folder names the instance: every lookup joins the instances
		// directory with the name. A folder renamed outside the launcher,
		// or placed under a "-legacy" name by the storage migration, keeps
		// the name of the folder it came from in its metadata.
		if base := e.Name(); !strings.EqualFold(strings.TrimSpace(m.Name), base) {
			m.Name = base
			persistName(dir, base)
		}
		out = append(out, m)
	}
	return out, nil
}

// persistName writes the folder name into the stored metadata, changing
// nothing else of it (unknown fields survive).
func persistName(versionDir, name string) {
	data, err := readMetaBytes(versionDir)
	if err != nil {
		return
	}
	var raw map[string]json.RawMessage
	if json.Unmarshal(data, &raw) != nil {
		return
	}
	enc, err := json.Marshal(name)
	if err != nil {
		return
	}
	raw["name"] = enc
	out, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		return
	}
	out = append(out, '\n')
	_ = fsx.WriteFileAtomic(metaPath(versionDir), out, 0o644)
	for _, p := range stateMetaPaths(versionDir) {
		if utils.FileExists(p) {
			_ = fsx.WriteFileAtomic(p, out, 0o644)
		}
	}
}

func ComputeVCRuntimeHash(versionDir string) (string, error) {
	path := filepath.Join(versionDir, "vcruntime140_1.dll")
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
