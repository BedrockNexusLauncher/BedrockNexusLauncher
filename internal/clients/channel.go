package clients

// Generic client channel / offline cache / compat gate (audit item 8, the
// Latite/Flarial model generalised). Latite's own flow in latite.go is
// unchanged; this file covers user-supplied DLLs from a custom file or URL
// (and release/nightly channels for clients that publish them), caches
// downloaded DLLs content-addressed by SHA-256 for offline reinstall, and
// gates installs on game-version compatibility. Compatibility is never
// claimed when it cannot be verified: an unstated supported version is
// "unknown", and unknown installs are allowed but reported as such.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	json "github.com/goccy/go-json"

	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/apppath"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/httpx"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/mods"
)

// Additional error codes for the generic channel/manifest paths.
const (
	ErrChannel       = "ERR_CLIENT_CHANNEL"
	ErrIncompatible  = "ERR_CLIENT_INCOMPATIBLE"
	ErrCustomNetwork = "ERR_CLIENT_NETWORK"
	ErrCustomDigest  = "ERR_CLIENT_DIGEST_MISMATCH"
	ErrNotDLL        = "ERR_CLIENT_NOT_DLL"
	ErrReservedName  = "ERR_CLIENT_RESERVED_NAME"
	ErrCacheMiss     = "ERR_CLIENT_CACHE_MISS"
	ErrManifestMiss  = "ERR_DLL_MANIFEST_MISSING"
)

// Channel is where a client DLL comes from.
type Channel string

const (
	ChannelRelease    Channel = "release"
	ChannelNightly    Channel = "nightly"
	ChannelCustomFile Channel = "custom-file"
	ChannelCustomURL  Channel = "custom-url"
)

func (c Channel) Valid() bool {
	switch c {
	case ChannelRelease, ChannelNightly, ChannelCustomFile, ChannelCustomURL:
		return true
	}
	return false
}

// ParseChannel accepts the channel values case-insensitively.
func ParseChannel(s string) (Channel, bool) {
	c := Channel(strings.ToLower(strings.TrimSpace(s)))
	return c, c.Valid()
}

// CheckCompat is the compat gate shared by all clients: "ok" only on an
// exact major.minor match with the client's stated supported game version,
// "newer-game"/"older-game" on a verified mismatch, "unknown" otherwise.
func CheckCompat(gameVersion, supportedGame string) string {
	return compat(gameVersion, supportedGame)
}

// ClientSource describes a user-supplied client DLL.
type ClientSource struct {
	Channel       Channel `json:"channel"`
	Name          string  `json:"name"`          // mod folder name; default: DLL stem
	Version       string  `json:"version"`       // free-form, recorded only
	SupportedGame string  `json:"supportedGame"` // e.g. 26.44, "" = unknown
	FilePath      string  `json:"filePath"`      // ChannelCustomFile
	URL           string  `json:"url"`           // other channels; https (loopback http allowed)
	DLLName       string  `json:"dllName"`       // default: base of FilePath/URL
	// SHA256, when set, is verified fail-closed. When empty the computed
	// hash is recorded and HashVerified in the result is false.
	SHA256 string `json:"sha256"`
}

// CustomInstallResult reports a generic client install.
type CustomInstallResult struct {
	Name         string  `json:"name"`
	DLLName      string  `json:"dllName"`
	SHA256       string  `json:"sha256"`
	Channel      Channel `json:"channel"`
	Version      string  `json:"version"`
	Compat       string  `json:"compat"`
	HashVerified bool    `json:"hashVerified"` // matched a caller-supplied hash
	Cached       bool    `json:"cached"`       // present in the offline cache
}

// CustomClientInfo is one generic client installed in an instance.
type CustomClientInfo struct {
	Name          string  `json:"name"`
	Enabled       bool    `json:"enabled"`
	Channel       Channel `json:"channel"`
	Version       string  `json:"version"`
	SHA256        string  `json:"sha256"`
	Source        string  `json:"source"`
	SupportedGame string  `json:"supportedGame"`
	InstalledAt   string  `json:"installedAt"`
}

// CacheEntry is one DLL in the offline cache, addressed by its SHA-256.
type CacheEntry struct {
	ID            string  `json:"id"` // == SHA256
	Name          string  `json:"name"`
	DLLName       string  `json:"dllName"`
	Channel       Channel `json:"channel"`
	Version       string  `json:"version"`
	SupportedGame string  `json:"supportedGame"`
	SourceURL     string  `json:"sourceUrl"`
	SHA256        string  `json:"sha256"`
	Size          int64   `json:"size"`
	CachedAt      string  `json:"cachedAt"`
	HashOK        bool    `json:"hashOk"` // file re-hashed during listing
}

type customState struct {
	Name          string  `json:"name"`
	Channel       Channel `json:"channel"`
	Version       string  `json:"version"`
	SHA256        string  `json:"sha256"`
	Source        string  `json:"source"`
	SupportedGame string  `json:"supportedGame"`
	InstalledAt   string  `json:"installedAt"`
}

func (m *Manager) httpClient() *http.Client {
	if m.HTTP != nil {
		return m.HTTP
	}
	return httpx.NewClient(2 * time.Minute)
}

func (m *Manager) versionsRoot() (string, string) {
	fn := m.VersionsDir
	if fn == nil {
		fn = apppath.VersionsDir
	}
	root, err := fn()
	if err != nil || strings.TrimSpace(root) == "" {
		return "", ErrAccessDir
	}
	return root, ""
}

func (m *Manager) modsDir(instance string) (string, string) {
	name := strings.TrimSpace(instance)
	if name == "" || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		return "", ErrInvalidName
	}
	root, code := m.versionsRoot()
	if code != "" {
		return "", code
	}
	return filepath.Join(root, name, "mods"), ""
}

func (m *Manager) cacheRoot() (string, string) {
	if m.CacheDir != nil {
		dir, err := m.CacheDir()
		if err != nil || strings.TrimSpace(dir) == "" {
			return "", ErrAccessDir
		}
		return dir, ""
	}
	return filepath.Join(apppath.CacheDir(), "clients"), ""
}

// InstallCustomDLL installs a user-supplied DLL as a preload-native mod.
// The compat gate runs before any download: a verified game-version
// mismatch is refused with ErrIncompatible unless allowIncompatible.
// Downloaded/file DLLs are added to the offline cache.
func (m *Manager) InstallCustomDLL(ctx context.Context, instance, gameVersion string,
	src ClientSource, allowIncompatible bool) (CustomInstallResult, string) {
	if !src.Channel.Valid() {
		return CustomInstallResult{}, ErrChannel
	}
	compatResult := CheckCompat(gameVersion, src.SupportedGame)
	if (compatResult == "newer-game" || compatResult == "older-game") && !allowIncompatible {
		return CustomInstallResult{Compat: compatResult}, ErrIncompatible
	}
	var data []byte
	var source string
	var code string
	switch src.Channel {
	case ChannelCustomFile:
		source = strings.TrimSpace(src.FilePath)
		data, code = readDLLFile(source)
	default:
		source = strings.TrimSpace(src.URL)
		data, code = m.downloadDLL(ctx, source)
	}
	if code != "" {
		return CustomInstallResult{Compat: compatResult}, code
	}
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	expected := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(
		strings.ToLower(strings.TrimSpace(src.SHA256)), "sha256:")))
	verified := false
	if expected != "" {
		if expected != digest {
			return CustomInstallResult{Compat: compatResult}, ErrCustomDigest
		}
		verified = true
	}
	dllName, code := resolveDLLName(src, source)
	if code != "" {
		return CustomInstallResult{Compat: compatResult}, code
	}
	name := strings.TrimSpace(src.Name)
	if name == "" {
		name = strings.TrimSuffix(dllName, filepath.Ext(dllName))
	}
	if name == "" || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		return CustomInstallResult{Compat: compatResult}, ErrInvalidName
	}
	if strings.EqualFold(name, LatiteModFolder) {
		return CustomInstallResult{Compat: compatResult}, ErrReservedName
	}
	entry := CacheEntry{
		ID: digest, Name: name, DLLName: dllName, Channel: src.Channel,
		Version: strings.TrimSpace(src.Version), SupportedGame: strings.TrimSpace(src.SupportedGame),
		SHA256: digest, Size: int64(len(data)),
	}
	if src.Channel != ChannelCustomFile {
		entry.SourceURL = source
	}
	cached := m.cacheStore(entry, data) == ""
	result, code := m.installDLLBytes(instance, name, dllName, data, customState{
		Name: name, Channel: src.Channel, Version: entry.Version, SHA256: digest,
		Source: source, SupportedGame: entry.SupportedGame,
	})
	result.Compat = compatResult
	result.HashVerified = verified
	result.Cached = cached
	return result, code
}

func readDLLFile(p string) ([]byte, string) {
	if p == "" {
		return nil, ErrNotDLL
	}
	fi, err := os.Stat(p)
	if err != nil || fi.IsDir() || fi.Size() == 0 || fi.Size() > maxDLLBytes {
		return nil, ErrNotDLL
	}
	data, err := os.ReadFile(p)
	if err != nil || len(data) == 0 || len(data) > maxDLLBytes {
		return nil, ErrNotDLL
	}
	return data, ""
}

func (m *Manager) downloadDLL(ctx context.Context, rawURL string) ([]byte, string) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return nil, ErrChannel
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && isLoopbackHost(u.Hostname())) {
		return nil, ErrChannel
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, ErrChannel
	}
	resp, err := m.httpClient().Do(req)
	if err != nil {
		return nil, ErrCustomNetwork
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, ErrCustomNetwork
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxDLLBytes+1))
	if err != nil {
		return nil, ErrCustomNetwork
	}
	if len(data) == 0 || len(data) > maxDLLBytes {
		return nil, ErrNotDLL
	}
	return data, ""
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func resolveDLLName(src ClientSource, source string) (string, string) {
	name := strings.TrimSpace(src.DLLName)
	if name == "" {
		if src.Channel == ChannelCustomFile {
			name = filepath.Base(source)
		} else if u, err := url.Parse(source); err == nil {
			name = pathBase(u.Path)
		}
	}
	if name == "" || name != filepath.Base(name) || strings.ContainsAny(name, `/\`) ||
		!strings.HasSuffix(strings.ToLower(name), ".dll") || len(name) <= len(".dll") {
		return "", ErrNotDLL
	}
	return name, ""
}

func pathBase(p string) string {
	p = strings.TrimSuffix(p, "/")
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[i+1:]
	}
	return p
}

// installDLLBytes is the shared tail of custom/cache installs: reserved-name
// guard, preload-native import preserving a disabled state, state file.
func (m *Manager) installDLLBytes(instance, name, dllName string, data []byte,
	st customState) (CustomInstallResult, string) {
	result := CustomInstallResult{
		Name: name, DLLName: dllName, SHA256: st.SHA256,
		Channel: st.Channel, Version: st.Version,
	}
	if name == "" || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		return result, ErrInvalidName
	}
	if strings.EqualFold(name, LatiteModFolder) {
		return result, ErrReservedName
	}
	modsRoot, code := m.modsDir(instance)
	if code != "" {
		return result, code
	}
	dir := filepath.Join(modsRoot, name)
	wasDisabled := fileExists(filepath.Join(dir, "manifest.json.close"))
	importDLL := m.ImportDLL
	if importDLL == nil {
		importDLL = mods.ImportDllToMods
	}
	version := st.Version
	if version == "" {
		version = "0.0.0"
	}
	if code := importDLL(strings.TrimSpace(instance), dllName, data, name,
		"preload-native", version, true); code != "" {
		return result, code
	}
	if wasDisabled {
		_ = os.Rename(filepath.Join(dir, "manifest.json"),
			filepath.Join(dir, "manifest.json.close"))
	}
	st.InstalledAt = time.Now().UTC().Format(time.RFC3339)
	b, _ := json.MarshalIndent(st, "", "  ")
	tmp := filepath.Join(dir, stateFileName+".tmp")
	if os.WriteFile(tmp, b, 0644) != nil || os.Rename(tmp, filepath.Join(dir, stateFileName)) != nil {
		_ = os.Remove(tmp)
		return result, ErrWrite
	}
	return result, ""
}

// ListCustomClients returns generic clients installed in the instance
// (mods folders whose state file carries a channel; Latite has none and
// is reported by Status instead).
func (m *Manager) ListCustomClients(instance string) ([]CustomClientInfo, string) {
	modsRoot, code := m.modsDir(instance)
	if code != "" {
		return nil, code
	}
	entries, err := os.ReadDir(modsRoot)
	if err != nil {
		return []CustomClientInfo{}, ""
	}
	out := []CustomClientInfo{}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(modsRoot, e.Name())
		b, err := os.ReadFile(filepath.Join(dir, stateFileName))
		if err != nil {
			continue
		}
		var st customState
		if json.Unmarshal(b, &st) != nil || !st.Channel.Valid() {
			continue
		}
		out = append(out, CustomClientInfo{
			Name: e.Name(), Channel: st.Channel, Version: st.Version,
			SHA256: st.SHA256, Source: st.Source, SupportedGame: st.SupportedGame,
			InstalledAt: st.InstalledAt,
			Enabled: fileExists(filepath.Join(dir, "manifest.json")) &&
				!fileExists(filepath.Join(dir, "manifest.json.close")),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, ""
}

// --- offline cache ----------------------------------------------------------

func (m *Manager) cacheStore(entry CacheEntry, data []byte) string {
	root, code := m.cacheRoot()
	if code != "" {
		return code
	}
	if err := os.MkdirAll(root, 0755); err != nil {
		return ErrWrite
	}
	dllPath := filepath.Join(root, entry.ID+".dll")
	if existing, err := os.ReadFile(dllPath); err != nil || fmt.Sprintf("%x", sha256.Sum256(existing)) != entry.ID {
		tmp := dllPath + ".tmp"
		if os.WriteFile(tmp, data, 0644) != nil || os.Rename(tmp, dllPath) != nil {
			_ = os.Remove(tmp)
			return ErrWrite
		}
	}
	entry.CachedAt = time.Now().UTC().Format(time.RFC3339)
	b, _ := json.MarshalIndent(entry, "", "  ")
	tmp := filepath.Join(root, entry.ID+".json.tmp")
	if os.WriteFile(tmp, b, 0644) != nil ||
		os.Rename(tmp, filepath.Join(root, entry.ID+".json")) != nil {
		_ = os.Remove(tmp)
		return ErrWrite
	}
	return ""
}

// ListCache lists the offline cache, re-hashing each DLL so a corrupted
// entry is reported (HashOK=false) instead of trusted.
func (m *Manager) ListCache() ([]CacheEntry, string) {
	root, code := m.cacheRoot()
	if code != "" {
		return nil, code
	}
	files, err := os.ReadDir(root)
	if err != nil {
		return []CacheEntry{}, ""
	}
	out := []CacheEntry{}
	for _, f := range files {
		if f.IsDir() || !strings.HasSuffix(strings.ToLower(f.Name()), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(root, f.Name()))
		if err != nil {
			continue
		}
		var entry CacheEntry
		if json.Unmarshal(b, &entry) != nil || len(entry.ID) != 64 {
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, entry.ID+".dll"))
		if err != nil {
			continue
		}
		entry.Size = int64(len(data))
		entry.HashOK = fmt.Sprintf("%x", sha256.Sum256(data)) == entry.ID
		out = append(out, entry)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].CachedAt < out[j].CachedAt
	})
	return out, ""
}

// InstallFromCache reinstalls a cached DLL with no network access. The
// cached bytes are verified against their content address first; a
// corrupted entry is refused with ErrCustomDigest.
func (m *Manager) InstallFromCache(instance, gameVersion, cacheID string,
	allowIncompatible bool) (CustomInstallResult, string) {
	id := strings.ToLower(strings.TrimSpace(cacheID))
	root, code := m.cacheRoot()
	if code != "" {
		return CustomInstallResult{}, code
	}
	if len(id) != 64 || strings.IndexFunc(id, func(r rune) bool {
		return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f')
	}) >= 0 {
		return CustomInstallResult{}, ErrCacheMiss
	}
	b, err := os.ReadFile(filepath.Join(root, id+".json"))
	if err != nil {
		return CustomInstallResult{}, ErrCacheMiss
	}
	var entry CacheEntry
	if json.Unmarshal(b, &entry) != nil {
		return CustomInstallResult{}, ErrCacheMiss
	}
	compatResult := CheckCompat(gameVersion, entry.SupportedGame)
	if (compatResult == "newer-game" || compatResult == "older-game") && !allowIncompatible {
		return CustomInstallResult{Compat: compatResult}, ErrIncompatible
	}
	data, err := os.ReadFile(filepath.Join(root, id+".dll"))
	if err != nil {
		return CustomInstallResult{Compat: compatResult}, ErrCacheMiss
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != id {
		return CustomInstallResult{Compat: compatResult}, ErrCustomDigest
	}
	result, code := m.installDLLBytes(instance, entry.Name, entry.DLLName, data, customState{
		Name: entry.Name, Channel: entry.Channel, Version: entry.Version,
		SHA256: id, Source: "cache:" + id, SupportedGame: entry.SupportedGame,
	})
	result.Compat = compatResult
	result.HashVerified = true
	result.Cached = true
	return result, code
}
