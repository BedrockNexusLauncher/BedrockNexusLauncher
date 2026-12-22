// Package modpack implements the base .mcmodpack export/import format.
//
// A .mcmodpack is a zip archive. The LeviLauncher format is a zip carrying
// lip.toml (remote items become exact-version lip dependencies, manual
// content is bundled). Nexus keeps that layout and adds manifest.json, a
// Nexus extension describing every item (kind, name, version, source URL or
// bundled path, size, SHA-256) so an import can be previewed, grouped and
// hash-verified before anything is written. Archives without manifest.json
// (plain Levi packs) still preview and import their lip.toml.
package modpack

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/fsx"
)

// Extension is the modpack file extension.
const Extension = ".mcmodpack"

// ManifestName is the Nexus-extension manifest entry inside the zip.
const ManifestName = "manifest.json"

// LipTomlName is the Levi-format dependency entry inside the zip.
const LipTomlName = "lip.toml"

// bundledPrefix roots all bundled manual content inside the zip:
// bundled/<kind>/<name>/... for directories, bundled/<kind>/<file> for files.
const bundledPrefix = "bundled/"

// FormatVersion is the current manifest.json schema version.
const FormatVersion = 1

var (
	// ErrNotConfirmed is returned by Import without ImportOptions.Confirm.
	// Call Preview for the dry-run instead.
	ErrNotConfirmed = errors.New("modpack: import not confirmed (preview first)")
	// ErrTraversal is returned when an archive entry would escape its target.
	ErrTraversal = errors.New("modpack: archive entry escapes target directory")
	// ErrHashMismatch is returned when bundled content fails SHA-256 checks.
	ErrHashMismatch = errors.New("modpack: bundled content hash mismatch")
	// ErrConflict is returned when import would overwrite existing content
	// without ImportOptions.Overwrite.
	ErrConflict = errors.New("modpack: import conflicts with existing content")
	// ErrInvalidManifest is returned for a malformed or unsupported manifest.
	ErrInvalidManifest = errors.New("modpack: invalid manifest")
)

// Kind classifies a modpack item.
type Kind string

const (
	KindMod          Kind = "mod"
	KindResourcePack Kind = "resource_pack"
	KindBehaviorPack Kind = "behavior_pack"
	KindSkinPack     Kind = "skin_pack"
	KindWorld        Kind = "world"
	KindShader       Kind = "shader"
	KindOther        Kind = "other"
)

// Item is one entry of Manifest.Items. Exactly one of SourceURL (remote,
// resolved by the caller after import) and BundledPath (content inside the
// zip) is set. Size is the total bundled byte size, or the declared remote
// size when known. SHA256 covers the bundled file, or for a bundled
// directory the sorted "<relpath>\x00<file-sha256>\n" lines of its files.
type Item struct {
	Kind        Kind   `json:"kind"`
	Name        string `json:"name"`
	Version     string `json:"version,omitempty"`
	SourceURL   string `json:"source_url,omitempty"`
	BundledPath string `json:"bundled_path,omitempty"`
	Size        int64  `json:"size"`
	SHA256      string `json:"sha256,omitempty"`
}

// Bundled reports whether the item's content is inside the archive.
func (it Item) Bundled() bool { return it.BundledPath != "" }

// Manifest is the manifest.json Nexus extension.
type Manifest struct {
	FormatVersion int       `json:"format_version"`
	Name          string    `json:"name"`
	GameVersion   string    `json:"game_version,omitempty"`
	Created       time.Time `json:"created"`
	Items         []Item    `json:"items"`
}

// ExportItem is one item to export. SourcePath (a local file or directory)
// bundles manual content; empty means a remote-only item identified by
// SourceURL. DeclaredSize is used for remote items when known.
type ExportItem struct {
	Kind         Kind
	Name         string
	Version      string
	SourceURL    string
	SourcePath   string
	DeclaredSize int64
}

// ExportRequest describes a pack to write with Export.
type ExportRequest struct {
	Name        string
	GameVersion string
	// LipTomlPath, when set and the file exists, is copied in as lip.toml
	// (the Levi-format dependency list). A missing file is skipped.
	LipTomlPath string
	Items       []ExportItem
	// Now overrides the manifest creation time (tests).
	Now time.Time
}

// Export writes req as a .mcmodpack zip at destPath, atomically (staging
// file + rename via fsx). It returns the manifest as written.
func Export(destPath string, req ExportRequest) (Manifest, error) {
	if strings.TrimSpace(req.Name) == "" {
		return Manifest{}, fmt.Errorf("%w: pack name is empty", ErrInvalidManifest)
	}
	now := req.Now
	if now.IsZero() {
		now = time.Now()
	}
	man := Manifest{
		FormatVersion: FormatVersion,
		Name:          req.Name,
		GameVersion:   req.GameVersion,
		Created:       now.UTC(),
	}
	seen := map[string]bool{}
	type bundledSrc struct {
		itemIdx int
		src     string
		isDir   bool
	}
	var bundled []bundledSrc
	for _, ei := range req.Items {
		if err := validateItemName(ei.Name); err != nil {
			return Manifest{}, err
		}
		kind := ei.Kind
		if kind == "" {
			kind = KindOther
		}
		key := string(kind) + "/" + ei.Name
		if seen[key] {
			return Manifest{}, fmt.Errorf("%w: duplicate item %s", ErrInvalidManifest, key)
		}
		seen[key] = true
		it := Item{Kind: kind, Name: ei.Name, Version: ei.Version, SourceURL: ei.SourceURL, Size: ei.DeclaredSize}
		if ei.SourcePath != "" {
			info, err := os.Stat(ei.SourcePath)
			if err != nil {
				return Manifest{}, err
			}
			if info.IsDir() {
				it.BundledPath = bundledPrefix + string(kind) + "/" + ei.Name + "/"
			} else {
				it.BundledPath = bundledPrefix + string(kind) + "/" + filepath.Base(ei.SourcePath)
			}
			size, sum, err := hashPath(ei.SourcePath)
			if err != nil {
				return Manifest{}, err
			}
			it.Size, it.SHA256 = size, sum
			bundled = append(bundled, bundledSrc{len(man.Items), ei.SourcePath, info.IsDir()})
		} else if ei.SourceURL == "" {
			return Manifest{}, fmt.Errorf("%w: item %s has neither source URL nor local path", ErrInvalidManifest, key)
		}
		man.Items = append(man.Items, it)
	}

	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return Manifest{}, err
	}
	f, err := fsx.CreateTemp(filepath.Dir(destPath), destPath)
	if err != nil {
		return Manifest{}, err
	}
	tmp := f.Name()
	zw := zip.NewWriter(f)
	writeErr := func() error {
		manJSON, err := json.MarshalIndent(man, "", "  ")
		if err != nil {
			return err
		}
		if err := writeZipBytes(zw, ManifestName, manJSON); err != nil {
			return err
		}
		if req.LipTomlPath != "" {
			data, err := os.ReadFile(req.LipTomlPath)
			if err == nil {
				if err := writeZipBytes(zw, LipTomlName, data); err != nil {
					return err
				}
			} else if !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		for _, b := range bundled {
			it := man.Items[b.itemIdx]
			if b.isDir {
				err = filepath.WalkDir(b.src, func(p string, d fs.DirEntry, err error) error {
					if err != nil || d.IsDir() {
						return err
					}
					rel, err := filepath.Rel(b.src, p)
					if err != nil {
						return err
					}
					return writeZipFile(zw, it.BundledPath+filepath.ToSlash(rel), p)
				})
			} else {
				err = writeZipFile(zw, it.BundledPath, b.src)
			}
			if err != nil {
				return err
			}
		}
		return zw.Close()
	}()
	if cerr := f.Close(); writeErr == nil {
		writeErr = cerr
	}
	if writeErr == nil {
		writeErr = os.Rename(tmp, destPath)
	}
	if writeErr != nil {
		_ = os.Remove(tmp)
		return Manifest{}, writeErr
	}
	return man, nil
}

// Conflict is one preview finding: importing would touch existing content.
type Conflict struct {
	Kind         Kind   `json:"kind,omitempty"`
	Name         string `json:"name"`
	ExistingPath string `json:"existing_path"`
	Reason       string `json:"reason"`
}

// Preview is the dry-run result: nothing is written to produce it.
type Preview struct {
	Manifest       Manifest        `json:"manifest"`
	HasLipToml     bool            `json:"has_lip_toml"`
	NexusManifest  bool            `json:"nexus_manifest"` // false for plain Levi packs
	Groups         map[Kind][]Item `json:"groups"`
	KindOrder      []Kind          `json:"kind_order"`
	TotalSize      int64           `json:"total_size"` // bundled sizes + declared remote sizes
	BundledSize    int64           `json:"bundled_size"`
	Conflicts      []Conflict      `json:"conflicts,omitempty"`
	HashMismatches []string        `json:"hash_mismatches,omitempty"` // item names
	Warnings       []string        `json:"warnings,omitempty"`
}

// PreviewArchive reads archivePath and reports what an import into
// targetDir would do, without writing anything. targetDir may be empty to
// skip conflict detection. Bundled hashes are verified here too.
func PreviewArchive(archivePath, targetDir string) (Preview, error) {
	r, err := zip.OpenReader(archivePath)
	if err != nil {
		return Preview{}, err
	}
	defer r.Close()
	return previewZip(&r.Reader, archivePath, targetDir)
}

func previewZip(r *zip.Reader, archivePath, targetDir string) (Preview, error) {
	var man *Manifest
	hasLip := false
	for _, f := range r.File {
		if err := checkEntryName(f.Name); err != nil {
			return Preview{}, err
		}
		switch f.Name {
		case ManifestName:
			m, err := readManifest(f)
			if err != nil {
				return Preview{}, err
			}
			man = &m
		case LipTomlName:
			hasLip = true
		}
	}
	p := Preview{HasLipToml: hasLip, Groups: map[Kind][]Item{}}
	if man == nil {
		if !hasLip {
			return Preview{}, fmt.Errorf("%w: neither %s nor %s present", ErrInvalidManifest, ManifestName, LipTomlName)
		}
		// Plain Levi pack: zip + lip.toml, no Nexus manifest.
		name := strings.TrimSuffix(filepath.Base(archivePath), Extension)
		p.Manifest = Manifest{FormatVersion: 0, Name: name}
		p.Warnings = append(p.Warnings, "no manifest.json (Levi-format pack): only lip.toml can be imported")
		return p, nil
	}
	p.Manifest = *man
	p.NexusManifest = true
	for _, it := range man.Items {
		if _, ok := p.Groups[it.Kind]; !ok {
			p.KindOrder = append(p.KindOrder, it.Kind)
		}
		p.Groups[it.Kind] = append(p.Groups[it.Kind], it)
		p.TotalSize += it.Size
		if it.Bundled() {
			p.BundledSize += it.Size
			ok, err := verifyBundled(r, it)
			if err != nil {
				return Preview{}, err
			}
			if !ok {
				p.HashMismatches = append(p.HashMismatches, it.Name)
			}
		} else {
			p.Warnings = append(p.Warnings, fmt.Sprintf("remote item %s (%s) needs download after import", it.Name, it.SourceURL))
		}
		if targetDir != "" && it.Bundled() {
			dest := itemDestDir(targetDir, it)
			if _, err := os.Stat(dest); err == nil {
				p.Conflicts = append(p.Conflicts, Conflict{
					Kind: it.Kind, Name: it.Name, ExistingPath: dest,
					Reason: "already exists in target",
				})
			}
		}
	}
	if targetDir != "" && hasLip {
		dest := filepath.Join(targetDir, LipTomlName)
		if _, err := os.Stat(dest); err == nil {
			p.Conflicts = append(p.Conflicts, Conflict{Name: LipTomlName, ExistingPath: dest, Reason: "already exists in target"})
		}
	}
	sort.Slice(p.KindOrder, func(i, j int) bool { return p.KindOrder[i] < p.KindOrder[j] })
	return p, nil
}

// ImportOptions gates Import. Confirm must be set explicitly (the user saw
// the Preview); Overwrite allows replacing conflicting existing content.
type ImportOptions struct {
	Confirm   bool
	Overwrite bool
}

// ImportResult reports what Import wrote and what remains for the caller.
type ImportResult struct {
	Manifest      Manifest `json:"manifest"`
	Imported      []Item   `json:"imported"`       // bundled items written
	PendingRemote []Item   `json:"pending_remote"` // remote items: caller downloads/installs
	LipTomlPath   string   `json:"lip_toml_path,omitempty"`
}

// Import extracts bundled content into targetDir/<kind>/<name>/ (files keep
// their file name under targetDir/<kind>/) and lip.toml into targetDir.
// Remote items are not downloaded here; they are returned as PendingRemote.
// Nothing is written unless opts.Confirm is set, hashes verify, and either
// there are no conflicts or opts.Overwrite is set.
func Import(archivePath, targetDir string, opts ImportOptions) (ImportResult, error) {
	if !opts.Confirm {
		return ImportResult{}, ErrNotConfirmed
	}
	r, err := zip.OpenReader(archivePath)
	if err != nil {
		return ImportResult{}, err
	}
	defer r.Close()

	p, err := previewZip(&r.Reader, archivePath, targetDir)
	if err != nil {
		return ImportResult{}, err
	}
	if len(p.HashMismatches) > 0 {
		return ImportResult{}, fmt.Errorf("%w: %s", ErrHashMismatch, strings.Join(p.HashMismatches, ", "))
	}
	if len(p.Conflicts) > 0 && !opts.Overwrite {
		names := make([]string, len(p.Conflicts))
		for i, c := range p.Conflicts {
			names[i] = c.Name
		}
		return ImportResult{}, fmt.Errorf("%w: %s", ErrConflict, strings.Join(names, ", "))
	}

	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return ImportResult{}, err
	}
	res := ImportResult{Manifest: p.Manifest}
	byEntry := map[string]*zip.File{}
	for _, f := range r.File {
		byEntry[f.Name] = f
	}
	for _, it := range p.Manifest.Items {
		if !it.Bundled() {
			res.PendingRemote = append(res.PendingRemote, it)
			continue
		}
		if err := extractItem(&r.Reader, it, targetDir, opts.Overwrite); err != nil {
			return ImportResult{}, err
		}
		res.Imported = append(res.Imported, it)
	}
	if p.HasLipToml {
		dest := filepath.Join(targetDir, LipTomlName)
		data, err := readZipFile(byEntry[LipTomlName])
		if err != nil {
			return ImportResult{}, err
		}
		if err := fsx.WriteFileAtomic(dest, data, 0o644); err != nil {
			return ImportResult{}, err
		}
		res.LipTomlPath = dest
	}
	return res, nil
}

// itemDestDir is where a bundled item lands: targetDir/<kind>/<name> for
// directories, targetDir/<kind>/<file> for single files.
func itemDestDir(targetDir string, it Item) string {
	if strings.HasSuffix(it.BundledPath, "/") {
		return filepath.Join(targetDir, string(it.Kind), it.Name)
	}
	return filepath.Join(targetDir, string(it.Kind), path.Base(it.BundledPath))
}

func extractItem(r *zip.Reader, it Item, targetDir string, overwrite bool) error {
	dest := itemDestDir(targetDir, it)
	if overwrite {
		if err := os.RemoveAll(dest); err != nil {
			return err
		}
	}
	if !strings.HasSuffix(it.BundledPath, "/") {
		for _, f := range r.File {
			if f.Name != it.BundledPath {
				continue
			}
			data, err := readZipFile(f)
			if err != nil {
				return err
			}
			return fsx.WriteFileAtomic(dest, data, 0o644)
		}
		return fmt.Errorf("%w: bundled entry %s missing", ErrInvalidManifest, it.BundledPath)
	}
	// Directory item: extract into a staging dir, then rename into place.
	parent := filepath.Dir(dest)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	staging, err := fsx.MkdirTemp(parent, dest)
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	found := false
	for _, f := range r.File {
		if !strings.HasPrefix(f.Name, it.BundledPath) || strings.HasSuffix(f.Name, "/") {
			continue
		}
		found = true
		rel := strings.TrimPrefix(f.Name, it.BundledPath)
		out, err := safeJoin(staging, rel)
		if err != nil {
			return err
		}
		data, err := readZipFile(f)
		if err != nil {
			return err
		}
		if err := fsx.WriteFileAtomic(out, data, 0o644); err != nil {
			return err
		}
	}
	if !found {
		return fmt.Errorf("%w: bundled entry %s missing", ErrInvalidManifest, it.BundledPath)
	}
	return os.Rename(staging, dest)
}

// verifyBundled recomputes an item's size+hash from the zip entries.
func verifyBundled(r *zip.Reader, it Item) (bool, error) {
	if it.SHA256 == "" {
		return true, nil // nothing declared to verify against
	}
	if !strings.HasSuffix(it.BundledPath, "/") {
		for _, f := range r.File {
			if f.Name == it.BundledPath {
				data, err := readZipFile(f)
				if err != nil {
					return false, err
				}
				sum := sha256.Sum256(data)
				return hex.EncodeToString(sum[:]) == it.SHA256 && int64(len(data)) == it.Size, nil
			}
		}
		return false, nil
	}
	var lines []string
	var total int64
	for _, f := range r.File {
		if !strings.HasPrefix(f.Name, it.BundledPath) || strings.HasSuffix(f.Name, "/") {
			continue
		}
		data, err := readZipFile(f)
		if err != nil {
			return false, err
		}
		sum := sha256.Sum256(data)
		rel := strings.TrimPrefix(f.Name, it.BundledPath)
		lines = append(lines, rel+"\x00"+hex.EncodeToString(sum[:])+"\n")
		total += int64(len(data))
	}
	if len(lines) == 0 {
		return false, nil
	}
	sort.Strings(lines)
	h := sha256.New()
	for _, l := range lines {
		h.Write([]byte(l))
	}
	return hex.EncodeToString(h.Sum(nil)) == it.SHA256 && total == it.Size, nil
}

// hashPath returns total size and SHA-256 of a file, or of a directory
// (sorted "<relpath>\x00<file-sha256>\n" lines, matching verifyBundled).
func hashPath(p string) (int64, string, error) {
	info, err := os.Stat(p)
	if err != nil {
		return 0, "", err
	}
	if !info.IsDir() {
		data, err := os.ReadFile(p)
		if err != nil {
			return 0, "", err
		}
		sum := sha256.Sum256(data)
		return int64(len(data)), hex.EncodeToString(sum[:]), nil
	}
	var lines []string
	var total int64
	err = filepath.WalkDir(p, func(fp string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(fp)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(p, fp)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		lines = append(lines, filepath.ToSlash(rel)+"\x00"+hex.EncodeToString(sum[:])+"\n")
		total += int64(len(data))
		return nil
	})
	if err != nil {
		return 0, "", err
	}
	sort.Strings(lines)
	h := sha256.New()
	for _, l := range lines {
		h.Write([]byte(l))
	}
	return total, hex.EncodeToString(h.Sum(nil)), nil
}

func readManifest(f *zip.File) (Manifest, error) {
	data, err := readZipFile(f)
	if err != nil {
		return Manifest{}, err
	}
	var man Manifest
	if err := json.Unmarshal(data, &man); err != nil {
		return Manifest{}, fmt.Errorf("%w: %v", ErrInvalidManifest, err)
	}
	if man.FormatVersion > FormatVersion {
		return Manifest{}, fmt.Errorf("%w: format_version %d newer than supported %d", ErrInvalidManifest, man.FormatVersion, FormatVersion)
	}
	for _, it := range man.Items {
		if err := validateItemName(it.Name); err != nil {
			return Manifest{}, err
		}
		if it.Bundled() {
			if err := checkEntryName(it.BundledPath); err != nil {
				return Manifest{}, err
			}
			if !strings.HasPrefix(it.BundledPath, bundledPrefix) {
				return Manifest{}, fmt.Errorf("%w: bundled_path %q outside %s", ErrInvalidManifest, it.BundledPath, bundledPrefix)
			}
		} else if it.SourceURL == "" {
			return Manifest{}, fmt.Errorf("%w: item %s has neither source_url nor bundled_path", ErrInvalidManifest, it.Name)
		}
	}
	return man, nil
}

// validateItemName rejects names that could escape a directory.
func validateItemName(name string) error {
	if name == "" || name == "." || name == ".." ||
		strings.ContainsAny(name, `/\`) || strings.Contains(name, "\x00") {
		return fmt.Errorf("%w: unsafe item name %q", ErrInvalidManifest, name)
	}
	return nil
}

// checkEntryName rejects absolute or traversing zip entry names.
func checkEntryName(name string) error {
	clean := path.Clean("/" + name)
	if clean != "/"+strings.TrimSuffix(name, "/") && name != "" {
		// path.Clean collapsed something (.., ., //) — treat as hostile
		// unless it was only a trailing slash, handled above.
		if strings.Contains(name, "..") {
			return fmt.Errorf("%w: %q", ErrTraversal, name)
		}
	}
	if path.IsAbs(name) || strings.HasPrefix(name, "../") || name == ".." ||
		strings.Contains(name, "/../") || strings.Contains(name, `\`) {
		return fmt.Errorf("%w: %q", ErrTraversal, name)
	}
	return nil
}

// safeJoin joins rel under base, refusing escapes.
func safeJoin(base, rel string) (string, error) {
	if err := checkEntryName(rel); err != nil {
		return "", err
	}
	out := filepath.Join(base, filepath.FromSlash(rel))
	relOut, err := filepath.Rel(base, out)
	if err != nil || relOut == ".." || strings.HasPrefix(relOut, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %q", ErrTraversal, rel)
	}
	return out, nil
}

func readZipFile(f *zip.File) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(rc)
}

func writeZipBytes(zw *zip.Writer, name string, data []byte) error {
	w, err := zw.Create(name)
	if err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}

func writeZipFile(zw *zip.Writer, name, src string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return writeZipBytes(zw, name, data)
}
