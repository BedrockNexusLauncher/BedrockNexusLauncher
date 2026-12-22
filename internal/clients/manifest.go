package clients

// SHA-256 hash manifest for every DLL in an instance's mods dir (the
// Flarial manifest idea, applied to all mods): generate records each DLL's
// hash, verify re-hashes and reports missing/mismatched/added files so a
// swapped or corrupted client DLL is visible instead of silently loaded.

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	json "github.com/goccy/go-json"
)

// DLLManifestFile lives in the instance mods dir.
const DLLManifestFile = "nexus-dll-manifest.json"

// DLLManifestEntry is one DLL, path relative to the mods dir (slash form).
type DLLManifestEntry struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// DLLManifest is the generated hash manifest.
type DLLManifest struct {
	Instance    string             `json:"instance"`
	GeneratedAt string             `json:"generatedAt"`
	Entries     []DLLManifestEntry `json:"entries"`
}

// ManifestMismatch is a DLL whose current hash differs from the manifest.
type ManifestMismatch struct {
	Path     string `json:"path"`
	Expected string `json:"expected"`
	Actual   string `json:"actual"`
}

// ManifestReport is the verify result. OK requires every manifest DLL
// present and matching, no unlisted DLLs, and no invalid manifest entries.
type ManifestReport struct {
	OK         bool               `json:"ok"`
	Checked    int                `json:"checked"`
	Missing    []string           `json:"missing"`
	Mismatched []ManifestMismatch `json:"mismatched"`
	Added      []string           `json:"added"`   // DLLs on disk, not in manifest
	Invalid    []string           `json:"invalid"` // manifest entries refused (traversal etc.)
}

// scanDLLs hashes every regular *.dll under modsRoot. Symlinks are not
// followed. Keys are slash-relative paths.
func scanDLLs(modsRoot string) (map[string]DLLManifestEntry, string) {
	out := map[string]DLLManifestEntry{}
	if _, err := os.Stat(modsRoot); os.IsNotExist(err) {
		return out, ""
	}
	err := filepath.WalkDir(modsRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(strings.ToLower(d.Name()), ".dll") {
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 || !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(modsRoot, p)
		if err != nil {
			return err
		}
		h, size, err := hashFileSize(p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		out[rel] = DLLManifestEntry{Path: rel, SHA256: h, Size: size}
		return nil
	})
	if err != nil {
		return nil, ErrWrite
	}
	return out, ""
}

func hashFileSize(p string) (string, int64, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// GenerateDLLManifest (re)writes the hash manifest for all DLLs currently
// in the instance mods dir and returns it.
func (m *Manager) GenerateDLLManifest(instance string) (DLLManifest, string) {
	modsRoot, code := m.modsDir(instance)
	if code != "" {
		return DLLManifest{}, code
	}
	if err := os.MkdirAll(modsRoot, 0755); err != nil {
		return DLLManifest{}, ErrWrite
	}
	scanned, code := scanDLLs(modsRoot)
	if code != "" {
		return DLLManifest{}, code
	}
	manifest := DLLManifest{
		Instance:    strings.TrimSpace(instance),
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Entries:     []DLLManifestEntry{},
	}
	for _, e := range scanned {
		manifest.Entries = append(manifest.Entries, e)
	}
	sort.Slice(manifest.Entries, func(i, j int) bool {
		return manifest.Entries[i].Path < manifest.Entries[j].Path
	})
	b, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return DLLManifest{}, ErrWrite
	}
	dest := filepath.Join(modsRoot, DLLManifestFile)
	tmp := dest + ".tmp"
	if os.WriteFile(tmp, b, 0644) != nil || os.Rename(tmp, dest) != nil {
		_ = os.Remove(tmp)
		return DLLManifest{}, ErrWrite
	}
	return manifest, ""
}

// VerifyDLLManifest re-hashes the mods dir against the stored manifest.
// Manifest entries that escape the mods dir are reported Invalid and never
// read. A missing manifest is ErrManifestMiss.
func (m *Manager) VerifyDLLManifest(instance string) (ManifestReport, string) {
	report := ManifestReport{
		Missing: []string{}, Mismatched: []ManifestMismatch{},
		Added: []string{}, Invalid: []string{},
	}
	modsRoot, code := m.modsDir(instance)
	if code != "" {
		return report, code
	}
	b, err := os.ReadFile(filepath.Join(modsRoot, DLLManifestFile))
	if err != nil {
		return report, ErrManifestMiss
	}
	var manifest DLLManifest
	if json.Unmarshal(b, &manifest) != nil {
		return report, ErrManifestMiss
	}
	scanned, code := scanDLLs(modsRoot)
	if code != "" {
		return report, code
	}
	seen := map[string]bool{}
	for _, e := range manifest.Entries {
		rel := strings.TrimSpace(strings.ReplaceAll(e.Path, `\`, "/"))
		if !validManifestPath(rel) || seen[strings.ToLower(rel)] {
			report.Invalid = append(report.Invalid, e.Path)
			continue
		}
		seen[strings.ToLower(rel)] = true
		report.Checked++
		actual, ok := scanned[rel]
		if !ok {
			// Present but not a regular DLL (e.g. replaced by a symlink)
			// counts as mismatched, absent counts as missing.
			if _, err := os.Lstat(filepath.Join(modsRoot, filepath.FromSlash(rel))); err == nil {
				report.Mismatched = append(report.Mismatched, ManifestMismatch{
					Path: rel, Expected: strings.ToLower(e.SHA256), Actual: "",
				})
			} else {
				report.Missing = append(report.Missing, rel)
			}
			continue
		}
		if !strings.EqualFold(actual.SHA256, e.SHA256) {
			report.Mismatched = append(report.Mismatched, ManifestMismatch{
				Path: rel, Expected: strings.ToLower(e.SHA256), Actual: actual.SHA256,
			})
		}
	}
	for rel := range scanned {
		if !seen[strings.ToLower(rel)] {
			report.Added = append(report.Added, rel)
		}
	}
	sort.Strings(report.Missing)
	sort.Strings(report.Added)
	sort.Strings(report.Invalid)
	sort.Slice(report.Mismatched, func(i, j int) bool {
		return report.Mismatched[i].Path < report.Mismatched[j].Path
	})
	report.OK = len(report.Missing) == 0 && len(report.Mismatched) == 0 &&
		len(report.Added) == 0 && len(report.Invalid) == 0
	return report, ""
}

func validManifestPath(rel string) bool {
	if rel == "" || strings.HasPrefix(rel, "/") ||
		(len(rel) > 1 && rel[1] == ':') ||
		!strings.HasSuffix(strings.ToLower(rel), ".dll") {
		return false
	}
	for _, part := range strings.Split(rel, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}
