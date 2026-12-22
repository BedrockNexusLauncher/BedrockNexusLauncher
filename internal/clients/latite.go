// Package clients manages optional third-party game clients that the
// launcher can install into an instance. Latite (LatiteClient/Latite,
// GPLv3) keeps its own identity and credit: the DLL is downloaded at
// runtime from its official GitHub release, never bundled with Bedrock
// Nexus, and installed through the existing preload-native mod system.
package clients

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	json "github.com/goccy/go-json"

	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/apppath"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/httpx"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/mods"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/versions"
)

const (
	// LatiteModFolder is the mods/ folder the client is installed into.
	LatiteModFolder = "Latite Client"
	latiteDLLName   = "Latite.dll"
	stateFileName   = "nexus-client.json"
	releaseAPI      = "https://api.github.com/repos/LatiteClient/Latite/releases/latest"
	repoURL         = "https://github.com/LatiteClient/Latite"
	maxDLLBytes     = 64 << 20 // Latite.dll is a few MB; refuse anything huge.
)

// Error codes surfaced to the frontend, matching the mods ERR_* style.
const (
	ErrInvalidName  = "ERR_INVALID_NAME"
	ErrNotInstalled = "ERR_LATITE_NOT_INSTALLED"
	ErrNetwork      = "ERR_LATITE_NETWORK"
	ErrNoAsset      = "ERR_LATITE_NO_ASSET"
	ErrNoDigest     = "ERR_LATITE_NO_DIGEST"
	ErrDigest       = "ERR_LATITE_DIGEST_MISMATCH"
	ErrWrite        = "ERR_WRITE_FILE"
	ErrAccessDir    = "ERR_ACCESS_VERSIONS_DIR"
)

// Release is the latest official Latite release, reduced to what the
// launcher needs.
type Release struct {
	Version       string `json:"version"`       // tag, e.g. v2.9.1
	SupportedGame string `json:"supportedGame"` // e.g. 26.44, "" if not stated
	DownloadURL   string `json:"downloadUrl"`
	SHA256        string `json:"sha256"`
	ReleaseURL    string `json:"releaseUrl"`
}

// Status is the per-instance Latite state shown in the UI.
type Status struct {
	Installed       bool   `json:"installed"`
	Enabled         bool   `json:"enabled"`
	Version         string `json:"version"`
	SHA256          string `json:"sha256"`
	SourceURL       string `json:"sourceUrl"`
	LatestVersion   string `json:"latestVersion"`
	UpdateAvailable bool   `json:"updateAvailable"`
	SupportedGame   string `json:"supportedGame"`
	GameVersion     string `json:"gameVersion"`
	// Compat: "ok" | "newer-game" | "older-game" | "unknown".
	Compat  string `json:"compat"`
	RepoURL string `json:"repoUrl"`
	Error   string `json:"error"` // ERR_* code from the last update check
}

type state struct {
	Version     string `json:"version"`
	SHA256      string `json:"sha256"`
	SourceURL   string `json:"sourceUrl"`
	InstalledAt string `json:"installedAt"`
}

// Manager is injectable for tests: HTTP client, release API URL and the
// versions root can be swapped; production uses DefaultManager.
type Manager struct {
	HTTP        *http.Client
	APIURL      string
	VersionsDir func() (string, error)
	// CacheDir is the offline client-DLL cache root (see channel.go);
	// nil means apppath.CacheDir()/clients.
	CacheDir func() (string, error)
	// ImportDLL installs verified bytes as a preload-native mod.
	ImportDLL func(instance, fileName string, data []byte, name, typ, version string, overwrite bool) string
}

func DefaultManager() *Manager {
	return &Manager{
		HTTP:        httpx.NewClient(2 * time.Minute),
		APIURL:      releaseAPI,
		VersionsDir: apppath.VersionsDir,
		ImportDLL:   mods.ImportDllToMods,
	}
}

var supportedRe = regexp.MustCompile(`(?i)(?:support(?:s|ed)?\s*\**\s*|version support[^0-9]*)([0-9]+(?:\.[0-9]+){1,3})`)

// ParseRelease extracts the Latite.dll asset from a GitHub release payload.
// Missing asset or missing sha256 digest is an error: downloads fail closed,
// an unverifiable DLL is never installed.
func ParseRelease(data []byte) (Release, error) {
	var raw struct {
		TagName string `json:"tag_name"`
		Name    string `json:"name"`
		Body    string `json:"body"`
		HTMLURL string `json:"html_url"`
		Assets  []struct {
			Name        string `json:"name"`
			Digest      string `json:"digest"`
			DownloadURL string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return Release{}, fmt.Errorf("%s: %w", ErrNetwork, err)
	}
	rel := Release{Version: strings.TrimSpace(raw.TagName), ReleaseURL: raw.HTMLURL}
	for _, a := range raw.Assets {
		if strings.EqualFold(a.Name, latiteDLLName) {
			rel.DownloadURL = a.DownloadURL
			rel.SHA256 = strings.TrimSpace(strings.TrimPrefix(strings.ToLower(a.Digest), "sha256:"))
			break
		}
	}
	if rel.DownloadURL == "" {
		return Release{}, errors.New(ErrNoAsset)
	}
	if len(rel.SHA256) != 64 {
		return Release{}, errors.New(ErrNoDigest)
	}
	if m := supportedRe.FindStringSubmatch(raw.Name + "\n" + raw.Body); m != nil {
		rel.SupportedGame = m[1]
	}
	return rel, nil
}

func (m *Manager) LatestRelease(ctx context.Context) (Release, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.APIURL, nil)
	if err != nil {
		return Release{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := m.HTTP.Do(req)
	if err != nil {
		return Release{}, fmt.Errorf("%s: %w", ErrNetwork, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Release{}, fmt.Errorf("%s: HTTP %d", ErrNetwork, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return Release{}, fmt.Errorf("%s: %w", ErrNetwork, err)
	}
	return ParseRelease(data)
}

// download fetches the DLL and verifies it against the release digest.
func (m *Manager) download(ctx context.Context, rel Release) ([]byte, error) {
	u, err := url.Parse(rel.DownloadURL)
	if err != nil || u.Scheme != "https" || u.Host != "github.com" {
		return nil, errors.New(ErrNoAsset)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rel.DownloadURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := m.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", ErrNetwork, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: HTTP %d", ErrNetwork, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxDLLBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", ErrNetwork, err)
	}
	if len(data) == 0 || len(data) > maxDLLBytes {
		return nil, errors.New(ErrNoAsset)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != strings.ToLower(rel.SHA256) {
		return nil, errors.New(ErrDigest)
	}
	return data, nil
}

func (m *Manager) modDir(instance string) (string, string) {
	name := strings.TrimSpace(instance)
	if name == "" || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		return "", ErrInvalidName
	}
	vroot, err := m.VersionsDir()
	if err != nil || strings.TrimSpace(vroot) == "" {
		return "", ErrAccessDir
	}
	return filepath.Join(vroot, name, "mods", LatiteModFolder), ""
}

func readState(dir string) (state, bool) {
	data, err := os.ReadFile(filepath.Join(dir, stateFileName))
	if err != nil {
		return state{}, false
	}
	var st state
	if json.Unmarshal(data, &st) != nil {
		return state{}, false
	}
	return st, true
}

// Status reports installed state without network access. gameVersion is the
// instance's Minecraft version ("" if unknown).
func (m *Manager) Status(instance, gameVersion string) Status {
	st := Status{GameVersion: strings.TrimSpace(gameVersion), Compat: "unknown", RepoURL: repoURL}
	dir, code := m.modDir(instance)
	if code != "" {
		return st
	}
	if _, err := os.Stat(filepath.Join(dir, latiteDLLName)); err != nil {
		return st
	}
	st.Installed = true
	st.Enabled = fileExists(filepath.Join(dir, "manifest.json")) &&
		!fileExists(filepath.Join(dir, "manifest.json.close"))
	if s, ok := readState(dir); ok {
		st.Version, st.SHA256, st.SourceURL = s.Version, s.SHA256, s.SourceURL
	}
	return st
}

// CheckUpdate fills LatestVersion/UpdateAvailable/Compat from the latest
// official release. Network failure returns the local status plus the code.
func (m *Manager) CheckUpdate(ctx context.Context, instance, gameVersion string) (Status, string) {
	st := m.Status(instance, gameVersion)
	rel, err := m.LatestRelease(ctx)
	if err != nil {
		st.Error = errCode(err)
		return st, st.Error
	}
	st.LatestVersion = rel.Version
	st.SupportedGame = rel.SupportedGame
	st.UpdateAvailable = st.Installed && rel.Version != "" && rel.Version != st.Version
	st.Compat = compat(gameVersion, rel.SupportedGame)
	return st, ""
}

// compat never claims support it cannot verify: only an exact
// major.minor match with the release's stated game version is "ok".
func compat(gameVersion, supported string) string {
	g := normalizeGame(gameVersion)
	s := normalizeGame(supported)
	if g == "" || s == "" {
		return "unknown"
	}
	// Compare major.minor only: patch builds of the same release line are
	// what client signatures target.
	g2, s2 := majorMinor(g), majorMinor(s)
	switch versions.CompareGameVersions(g2, s2) {
	case 0:
		return "ok"
	case 1:
		return "newer-game"
	default:
		return "older-game"
	}
}

func normalizeGame(v string) string {
	v = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(v), "v"))
	// Game versions may be stored as 1.26.44.1 while Latite states 26.44.
	if strings.HasPrefix(v, "1.") && len(strings.Split(v, ".")) >= 3 {
		v = strings.TrimPrefix(v, "1.")
	}
	return v
}

func majorMinor(v string) string {
	parts := strings.Split(v, ".")
	if len(parts) > 2 {
		parts = parts[:2]
	}
	return strings.Join(parts, ".")
}

// Install downloads the latest official Latite.dll, verifies SHA-256 and
// installs (or updates) it as a preload-native mod. On any failure the
// previously installed DLL is left untouched. Returns "" or an ERR_* code.
func (m *Manager) Install(ctx context.Context, instance string) string {
	dir, code := m.modDir(instance)
	if code != "" {
		return code
	}
	wasDisabled := fileExists(filepath.Join(dir, "manifest.json.close"))
	rel, err := m.LatestRelease(ctx)
	if err != nil {
		return errCode(err)
	}
	data, err := m.download(ctx, rel)
	if err != nil {
		return errCode(err)
	}
	if code := m.ImportDLL(strings.TrimSpace(instance), latiteDLLName, data,
		LatiteModFolder, "preload-native", strings.TrimPrefix(rel.Version, "v"), true); code != "" {
		return code
	}
	// ImportDllToMods always writes an enabled manifest; restore a
	// previously disabled state so updates don't silently re-enable.
	if wasDisabled {
		_ = os.Rename(filepath.Join(dir, "manifest.json"),
			filepath.Join(dir, "manifest.json.close"))
	}
	st := state{Version: rel.Version, SHA256: strings.ToLower(rel.SHA256),
		SourceURL: rel.DownloadURL, InstalledAt: time.Now().UTC().Format(time.RFC3339)}
	b, _ := json.MarshalIndent(st, "", "  ")
	tmp := filepath.Join(dir, stateFileName+".tmp")
	if os.WriteFile(tmp, b, 0644) != nil || os.Rename(tmp, filepath.Join(dir, stateFileName)) != nil {
		_ = os.Remove(tmp)
		return ErrWrite
	}
	return ""
}

// SetEnabled toggles the client without uninstalling.
func (m *Manager) SetEnabled(instance string, enabled bool) string {
	dir, code := m.modDir(instance)
	if code != "" {
		return code
	}
	if _, err := os.Stat(filepath.Join(dir, latiteDLLName)); err != nil {
		return ErrNotInstalled
	}
	manifest := filepath.Join(dir, "manifest.json")
	closed := manifest + ".close"
	if enabled {
		if fileExists(manifest) {
			return ""
		}
		if err := os.Rename(closed, manifest); err != nil {
			return ErrWrite
		}
		return ""
	}
	if fileExists(closed) {
		return ""
	}
	if err := os.Rename(manifest, closed); err != nil {
		return ErrWrite
	}
	return ""
}

// Uninstall removes the client DLL, manifest and state from the instance.
func (m *Manager) Uninstall(instance string) string {
	dir, code := m.modDir(instance)
	if code != "" {
		return code
	}
	if _, err := os.Stat(dir); err != nil {
		return ErrNotInstalled
	}
	if err := os.RemoveAll(dir); err != nil {
		return ErrWrite
	}
	return ""
}

func fileExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

func errCode(err error) string {
	msg := err.Error()
	for _, code := range []string{ErrNetwork, ErrNoAsset, ErrNoDigest, ErrDigest} {
		if strings.HasPrefix(msg, code) {
			return code
		}
	}
	return ErrNetwork
}
