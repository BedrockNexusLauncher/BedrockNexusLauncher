// Package shaders manages RenderDragon shader packs per instance.
//
// A shader pack is any zip containing renderer/materials/*.material.bin
// (the Jiayi model): importing stages the materials under
// <instance>/shaders/<name>/ with a nexus-shader.json state file, enabling
// copies them into the instance's data/renderer/materials/ after backing up
// the files they replace, and disabling (or RestoreVanilla) puts the exact
// pre-enable files back and verifies them by SHA-256. Only one shader is
// enabled at a time. Nothing here claims compatibility it cannot verify:
// a material is "ok" only when it parses with internal/materialbin and its
// material file version equals the instance game's RenderChunk version
// (the same rule as contentmgr's material compatibility check).
package shaders

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	json "github.com/goccy/go-json"

	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/apppath"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/materialbin"
)

// Error codes surfaced to the frontend, matching the clients/mods ERR_* style.
const (
	ErrInvalidName   = "ERR_INVALID_NAME"
	ErrAccessDir     = "ERR_ACCESS_VERSIONS_DIR"
	ErrWrite         = "ERR_WRITE_FILE"
	ErrBadZip        = "ERR_SHADER_BAD_ZIP"
	ErrNoMaterials   = "ERR_SHADER_NO_MATERIALS"
	ErrTooLarge      = "ERR_SHADER_TOO_LARGE"
	ErrDuplicate     = "ERR_SHADER_DUPLICATE_MATERIAL"
	ErrNotInstalled  = "ERR_SHADER_NOT_INSTALLED"
	ErrNoGameDir     = "ERR_SHADER_NO_GAME_DIR"
	ErrBackupMissing = "ERR_SHADER_BACKUP_MISSING"
	ErrModified      = "ERR_SHADER_GAME_FILES_MODIFIED"
	ErrVerify        = "ERR_SHADER_VERIFY_FAILED"
)

// Compat values: "ok" | "unknown" | "incompatible".
const (
	CompatOK           = "ok"
	CompatUnknown      = "unknown"
	CompatIncompatible = "incompatible"
)

const (
	stateFileName  = "nexus-shader.json"
	backupDirName  = ".vanilla-backup"
	backupFileName = "backup.json"

	maxZipEntries    = 4096
	maxMaterials     = 512
	maxMaterialBytes = 64 << 20
	maxTotalBytes    = 256 << 20
)

// MaterialInfo is one .material.bin in a pack or installed shader.
type MaterialInfo struct {
	File            string `json:"file"`
	SHA256          string `json:"sha256"`
	Size            int64  `json:"size"`
	MaterialVersion uint64 `json:"materialVersion"` // 0 when unparseable
	ParseOK         bool   `json:"parseOk"`
	Compat          string `json:"compat"`
}

// PackInfo is the result of inspecting a shader zip without installing it.
// Compat is judged without a game instance, so it is "unknown" unless a
// material does not parse at all ("incompatible").
type PackInfo struct {
	Name         string         `json:"name"` // from manifest.json, "" if none
	SHA256       string         `json:"sha256"`
	Materials    []MaterialInfo `json:"materials"`
	Compat       string         `json:"compat"`
	IgnoredFiles int            `json:"ignoredFiles"` // non-material entries, not installed
}

// ShaderInfo is one staged shader in an instance, with compat judged
// against that instance's game materials.
type ShaderInfo struct {
	Name                string         `json:"name"`
	SHA256              string         `json:"sha256"`
	Enabled             bool           `json:"enabled"`
	Source              string         `json:"source"`
	InstalledAt         string         `json:"installedAt"`
	Materials           []MaterialInfo `json:"materials"`
	Compat              string         `json:"compat"`
	GameMaterialVersion uint64         `json:"gameMaterialVersion"` // 0 = unknown
	// ActiveVerified is true only when enabled and every material in the
	// game dir still hashes to the staged copy.
	ActiveVerified bool `json:"activeVerified"`
}

// RestoreReport describes a return to the pre-enable (vanilla) state.
type RestoreReport struct {
	WasEnabled string   `json:"wasEnabled"` // shader that was active, "" if none
	Restored   []string `json:"restored"`   // vanilla files put back
	Removed    []string `json:"removed"`    // shader-added files deleted
	Verified   bool     `json:"verified"`   // every file checked by hash/absent
}

// Manager is injectable for tests; production uses DefaultManager.
type Manager struct {
	VersionsDir func() (string, error)
}

func DefaultManager() *Manager {
	return &Manager{VersionsDir: apppath.VersionsDir}
}

type materialState struct {
	File            string `json:"file"`
	SHA256          string `json:"sha256"`
	Size            int64  `json:"size"`
	MaterialVersion uint64 `json:"materialVersion"`
	ParseOK         bool   `json:"parseOk"`
}

type shaderState struct {
	Name        string          `json:"name"`
	SHA256      string          `json:"sha256"`
	Source      string          `json:"source"`
	InstalledAt string          `json:"installedAt"`
	Enabled     bool            `json:"enabled"`
	Materials   []materialState `json:"materials"`
}

// --- inspection -----------------------------------------------------------

type zipMaterial struct {
	info MaterialInfo
	data []byte
}

// InspectZip detects a shader pack in zip bytes and lists its materials.
// It installs nothing and never extracts non-material entries.
func InspectZip(data []byte) (PackInfo, string) {
	pack, _, code := inspectZip(data)
	return pack, code
}

func inspectZip(data []byte) (PackInfo, []zipMaterial, string) {
	if len(data) == 0 {
		return PackInfo{}, nil, ErrBadZip
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return PackInfo{}, nil, ErrBadZip
	}
	if len(zr.File) > maxZipEntries {
		return PackInfo{}, nil, ErrTooLarge
	}
	sum := sha256.Sum256(data)
	pack := PackInfo{SHA256: hex.EncodeToString(sum[:]), Compat: CompatUnknown}
	byFile := map[string]zipMaterial{}
	var manifestData []byte
	manifestDepth := 1 << 30
	var total int64
	for _, f := range zr.File {
		name := strings.ReplaceAll(f.Name, `\`, "/")
		if f.FileInfo().IsDir() || strings.HasSuffix(name, "/") {
			continue
		}
		base, isMaterial, unsafe := materialEntry(name)
		if unsafe {
			return PackInfo{}, nil, ErrBadZip
		}
		if !isMaterial {
			pack.IgnoredFiles++
			if strings.EqualFold(path.Base(name), "manifest.json") {
				if d := strings.Count(name, "/"); d < manifestDepth && f.UncompressedSize64 <= 1<<20 {
					if b, err := readZipEntry(f, 1<<20); err == nil {
						manifestData, manifestDepth = b, d
					}
				}
			}
			continue
		}
		if f.Mode()&os.ModeSymlink != 0 {
			return PackInfo{}, nil, ErrBadZip
		}
		if f.UncompressedSize64 > maxMaterialBytes {
			return PackInfo{}, nil, ErrTooLarge
		}
		total += int64(f.UncompressedSize64)
		if total > maxTotalBytes || len(byFile) >= maxMaterials {
			return PackInfo{}, nil, ErrTooLarge
		}
		b, err := readZipEntry(f, maxMaterialBytes)
		if err != nil {
			return PackInfo{}, nil, ErrBadZip
		}
		msum := sha256.Sum256(b)
		info := MaterialInfo{
			File: base, SHA256: hex.EncodeToString(msum[:]),
			Size: int64(len(b)), Compat: CompatUnknown,
		}
		if def, _, err := materialbin.ParseAuto(b); err == nil {
			info.ParseOK = true
			info.MaterialVersion = def.Version
		} else {
			info.Compat = CompatIncompatible
		}
		if prev, dup := byFile[strings.ToLower(base)]; dup {
			if prev.info.SHA256 != info.SHA256 {
				return PackInfo{}, nil, ErrDuplicate
			}
			continue // identical copy (e.g. subpack duplicate)
		}
		byFile[strings.ToLower(base)] = zipMaterial{info: info, data: b}
	}
	if len(byFile) == 0 {
		return PackInfo{}, nil, ErrNoMaterials
	}
	mats := make([]zipMaterial, 0, len(byFile))
	for _, m := range byFile {
		mats = append(mats, m)
	}
	sort.Slice(mats, func(i, j int) bool { return mats[i].info.File < mats[j].info.File })
	for _, m := range mats {
		pack.Materials = append(pack.Materials, m.info)
	}
	pack.Compat = worstCompat(pack.Materials)
	pack.Name = manifestName(manifestData)
	return pack, mats, ""
}

// materialEntry reports whether a zip entry is renderer/materials/*.material.bin
// (any prefix, including subpacks/<x>/), returning its base name. Entries
// with traversal or absolute paths are unsafe.
func materialEntry(name string) (base string, isMaterial, unsafe bool) {
	if strings.HasPrefix(name, "/") || (len(name) > 1 && name[1] == ':') {
		return "", false, true
	}
	parts := strings.Split(name, "/")
	for _, p := range parts {
		if p == ".." {
			return "", false, true
		}
	}
	if len(parts) < 3 {
		return "", false, false
	}
	dir := parts[len(parts)-3 : len(parts)-1]
	file := parts[len(parts)-1]
	if !strings.EqualFold(dir[0], "renderer") || !strings.EqualFold(dir[1], "materials") {
		return "", false, false
	}
	if !strings.HasSuffix(strings.ToLower(file), ".material.bin") ||
		len(file) <= len(".material.bin") {
		return "", false, false
	}
	return file, true, false
}

func readZipEntry(f *zip.File, limit int64) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, io.ErrUnexpectedEOF
	}
	return b, nil
}

func manifestName(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	var m struct {
		Header struct {
			Name string `json:"name"`
		} `json:"header"`
	}
	if json.Unmarshal(data, &m) != nil {
		return ""
	}
	name := strings.TrimSpace(m.Header.Name)
	// Strip Bedrock formatting codes (§x) for display/naming.
	var b strings.Builder
	skip := false
	for _, r := range name {
		if skip {
			skip = false
			continue
		}
		if r == '§' {
			skip = true
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func worstCompat(mats []MaterialInfo) string {
	compat := CompatOK
	for _, m := range mats {
		if m.Compat == CompatIncompatible {
			return CompatIncompatible
		}
		if m.Compat == CompatUnknown {
			compat = CompatUnknown
		}
	}
	return compat
}

// compatFor judges one material against the game's material version
// (0 = game version unknown). Equal versions are the only "ok", matching
// contentmgr.CheckResourcePackMaterialCompatibility.
func compatFor(m materialState, gameVersion uint64) string {
	if !m.ParseOK {
		return CompatIncompatible
	}
	if gameVersion == 0 {
		return CompatUnknown
	}
	if m.MaterialVersion == gameVersion {
		return CompatOK
	}
	return CompatIncompatible
}

// --- paths ----------------------------------------------------------------

func validName(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." || strings.HasPrefix(name, ".") {
		return false
	}
	return !strings.ContainsAny(name, `/\<>:"|?*`) &&
		strings.IndexFunc(name, func(r rune) bool { return r < 0x20 }) < 0
}

func (m *Manager) instanceDir(instance string) (string, string) {
	name := strings.TrimSpace(instance)
	if !validName(name) {
		return "", ErrInvalidName
	}
	fn := m.VersionsDir
	if fn == nil {
		fn = apppath.VersionsDir
	}
	vroot, err := fn()
	if err != nil || strings.TrimSpace(vroot) == "" {
		return "", ErrAccessDir
	}
	return filepath.Join(vroot, name), ""
}

func shadersDir(instanceDir string) string { return filepath.Join(instanceDir, "shaders") }
func gameMaterialsDir(instanceDir string) string {
	return filepath.Join(instanceDir, "data", "renderer", "materials")
}

// gameMaterialVersion parses the instance's RenderChunk.material.bin;
// 0 means unknown (missing or unparseable) and compat stays "unknown".
func gameMaterialVersion(instanceDir string) uint64 {
	b, err := os.ReadFile(filepath.Join(gameMaterialsDir(instanceDir), "RenderChunk.material.bin"))
	if err != nil {
		return 0
	}
	def, _, err := materialbin.ParseAuto(b)
	if err != nil {
		return 0
	}
	return def.Version
}

func readState(dir string) (shaderState, bool) {
	b, err := os.ReadFile(filepath.Join(dir, stateFileName))
	if err != nil {
		return shaderState{}, false
	}
	var st shaderState
	if json.Unmarshal(b, &st) != nil || !validName(st.Name) {
		return shaderState{}, false
	}
	return st, true
}

func writeState(dir string, st shaderState) string {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return ErrWrite
	}
	if writeFileAtomic(filepath.Join(dir, stateFileName), b) != nil {
		return ErrWrite
	}
	return ""
}

func writeFileAtomic(dest string, data []byte) error {
	tmp := dest + ".tmp"
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		return err
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func hashFile(p string) (string, error) {
	f, err := os.Open(p)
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

func (m *Manager) infoFor(instanceDir string, st shaderState) ShaderInfo {
	gameVer := gameMaterialVersion(instanceDir)
	info := ShaderInfo{
		Name: st.Name, SHA256: st.SHA256, Enabled: st.Enabled,
		Source: st.Source, InstalledAt: st.InstalledAt,
		GameMaterialVersion: gameVer,
	}
	for _, ms := range st.Materials {
		info.Materials = append(info.Materials, MaterialInfo{
			File: ms.File, SHA256: ms.SHA256, Size: ms.Size,
			MaterialVersion: ms.MaterialVersion, ParseOK: ms.ParseOK,
			Compat: compatFor(ms, gameVer),
		})
	}
	info.Compat = worstCompat(info.Materials)
	if st.Enabled {
		info.ActiveVerified = true
		for _, ms := range st.Materials {
			h, err := hashFile(filepath.Join(gameMaterialsDir(instanceDir), ms.File))
			if err != nil || h != ms.SHA256 {
				info.ActiveVerified = false
				break
			}
		}
	}
	return info
}

// --- import / list ----------------------------------------------------------

// Import stages a shader zip into the instance (disabled). name may be ""
// to use the pack manifest name. Re-importing the same name replaces the
// staged copy; if it was enabled it is first restored to vanilla.
func (m *Manager) Import(instance, name, source string, zipData []byte) (ShaderInfo, string) {
	idir, code := m.instanceDir(instance)
	if code != "" {
		return ShaderInfo{}, code
	}
	pack, mats, code := inspectZip(zipData)
	if code != "" {
		return ShaderInfo{}, code
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = pack.Name
	}
	if !validName(name) {
		return ShaderInfo{}, ErrInvalidName
	}
	root := shadersDir(idir)
	dest := filepath.Join(root, name)
	if st, ok := readState(dest); ok && st.Enabled {
		if code := m.setEnabled(idir, name, false, false); code != "" {
			return ShaderInfo{}, code
		}
	}
	if err := os.MkdirAll(root, 0755); err != nil {
		return ShaderInfo{}, ErrWrite
	}
	tmp, err := os.MkdirTemp(root, ".import-*")
	if err != nil {
		return ShaderInfo{}, ErrWrite
	}
	defer os.RemoveAll(tmp)
	matDir := filepath.Join(tmp, "renderer", "materials")
	if err := os.MkdirAll(matDir, 0755); err != nil {
		return ShaderInfo{}, ErrWrite
	}
	st := shaderState{
		Name: name, SHA256: pack.SHA256, Source: strings.TrimSpace(source),
		InstalledAt: time.Now().UTC().Format(time.RFC3339),
	}
	for _, zm := range mats {
		if err := os.WriteFile(filepath.Join(matDir, zm.info.File), zm.data, 0644); err != nil {
			return ShaderInfo{}, ErrWrite
		}
		st.Materials = append(st.Materials, materialState{
			File: zm.info.File, SHA256: zm.info.SHA256, Size: zm.info.Size,
			MaterialVersion: zm.info.MaterialVersion, ParseOK: zm.info.ParseOK,
		})
	}
	if code := writeState(tmp, st); code != "" {
		return ShaderInfo{}, code
	}
	if err := os.RemoveAll(dest); err != nil {
		return ShaderInfo{}, ErrWrite
	}
	if err := os.Rename(tmp, dest); err != nil {
		return ShaderInfo{}, ErrWrite
	}
	return m.infoFor(idir, st), ""
}

// List returns every staged shader in the instance, sorted by name.
// Directories without a readable state file are ignored.
func (m *Manager) List(instance string) ([]ShaderInfo, string) {
	idir, code := m.instanceDir(instance)
	if code != "" {
		return nil, code
	}
	entries, err := os.ReadDir(shadersDir(idir))
	if err != nil {
		return []ShaderInfo{}, ""
	}
	out := []ShaderInfo{}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if st, ok := readState(filepath.Join(shadersDir(idir), e.Name())); ok {
			out = append(out, m.infoFor(idir, st))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, ""
}
