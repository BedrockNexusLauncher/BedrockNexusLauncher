// Package instancebackup provides timestamped com.mojang backups with
// list/restore/retention, plus a doctor that reports instance health
// problems with explicit, opt-in fixes (nothing is ever auto-fixed).
//
// This is the clean-room base layer: a backup is a plain zip whose entries
// live under "com.mojang/" plus a backup.json manifest entry. Caches and
// logs are excluded. Restore is traversal-safe and refuses to overwrite
// existing files unless explicitly allowed.
package instancebackup

import (
	"archive/zip"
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

// ManifestName is the backup manifest entry inside the zip.
const ManifestName = "backup.json"

// comMojangPrefix roots every backed-up file inside the zip.
const comMojangPrefix = "com.mojang/"

// timeLayout is the timestamp format used in backup file names.
const timeLayout = "20060102-150405"

var (
	// ErrNotConfirmed is returned by Restore without RestoreOptions.Confirm.
	ErrNotConfirmed = errors.New("instancebackup: restore not confirmed")
	// ErrTraversal is returned when an archive entry would escape its target.
	ErrTraversal = errors.New("instancebackup: archive entry escapes target directory")
	// ErrConflict is returned when restore would overwrite existing files
	// without RestoreOptions.Overwrite.
	ErrConflict = errors.New("instancebackup: restore conflicts with existing files")
	// ErrInvalidArchive is returned for archives that are not backups.
	ErrInvalidArchive = errors.New("instancebackup: invalid backup archive")
	// ErrUnknownFix is returned by ApplyFix for unregistered fix IDs.
	ErrUnknownFix = errors.New("instancebackup: unknown or non-automatable fix")
)

// excludedSegments are directory names never backed up (caches and logs),
// matched case-insensitively at any depth.
var excludedSegments = map[string]bool{
	"cache": true, "caches": true, "log": true, "logs": true,
}

// BackupInfo describes one backup archive.
type BackupInfo struct {
	Path         string    `json:"path"`
	InstanceName string    `json:"instance_name"`
	Created      time.Time `json:"created"`
	FileCount    int       `json:"file_count"`
	TotalSize    int64     `json:"total_size"` // uncompressed bytes
	ArchiveSize  int64     `json:"archive_size"`
}

type backupManifest struct {
	FormatVersion int       `json:"format_version"`
	InstanceName  string    `json:"instance_name"`
	Created       time.Time `json:"created"`
	FileCount     int       `json:"file_count"`
	TotalSize     int64     `json:"total_size"`
}

// BackupOptions customises Backup.
type BackupOptions struct {
	InstanceName string
	Now          time.Time // tests
}

// Backup zips comMojangDir into backupDir as
// "<instance>-<yyyymmdd-hhmmss>.zip", excluding cache/log directories and
// *.log files, skipping symlinks. The write is atomic (staging + rename).
func Backup(comMojangDir, backupDir string, opts BackupOptions) (BackupInfo, error) {
	info, err := os.Stat(comMojangDir)
	if err != nil {
		return BackupInfo{}, err
	}
	if !info.IsDir() {
		return BackupInfo{}, fmt.Errorf("%w: %s is not a directory", ErrInvalidArchive, comMojangDir)
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	name := sanitizeName(opts.InstanceName)
	if name == "" {
		name = "instance"
	}
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		return BackupInfo{}, err
	}
	dest := filepath.Join(backupDir, name+"-"+now.Format(timeLayout)+".zip")
	// Avoid clobbering a backup taken in the same second.
	for i := 2; ; i++ {
		if _, err := os.Stat(dest); errors.Is(err, fs.ErrNotExist) {
			break
		}
		dest = filepath.Join(backupDir, fmt.Sprintf("%s-%s-%d.zip", name, now.Format(timeLayout), i))
	}

	type entry struct{ src, arc string }
	var entries []entry
	var total int64
	err = filepath.WalkDir(comMojangDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if p != comMojangDir && excludedSegments[strings.ToLower(d.Name())] {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(strings.ToLower(d.Name()), ".log") {
			return nil
		}
		rel, err := filepath.Rel(comMojangDir, p)
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		total += fi.Size()
		entries = append(entries, entry{p, comMojangPrefix + filepath.ToSlash(rel)})
		return nil
	})
	if err != nil {
		return BackupInfo{}, err
	}

	man := backupManifest{
		FormatVersion: 1, InstanceName: opts.InstanceName,
		Created: now.UTC(), FileCount: len(entries), TotalSize: total,
	}
	f, err := fsx.CreateTemp(backupDir, dest)
	if err != nil {
		return BackupInfo{}, err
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
		for _, e := range entries {
			data, err := os.ReadFile(e.src)
			if err != nil {
				return err
			}
			if err := writeZipBytes(zw, e.arc, data); err != nil {
				return err
			}
		}
		return zw.Close()
	}()
	if cerr := f.Close(); writeErr == nil {
		writeErr = cerr
	}
	if writeErr == nil {
		writeErr = os.Rename(tmp, dest)
	}
	if writeErr != nil {
		_ = os.Remove(tmp)
		return BackupInfo{}, writeErr
	}
	st, err := os.Stat(dest)
	if err != nil {
		return BackupInfo{}, err
	}
	return BackupInfo{
		Path: dest, InstanceName: opts.InstanceName, Created: man.Created,
		FileCount: man.FileCount, TotalSize: man.TotalSize, ArchiveSize: st.Size(),
	}, nil
}

// List returns the backups in backupDir, newest first. Files that are not
// readable backup zips are skipped.
func List(backupDir string) ([]BackupInfo, error) {
	dirEntries, err := os.ReadDir(backupDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []BackupInfo
	for _, de := range dirEntries {
		if de.IsDir() || !strings.HasSuffix(strings.ToLower(de.Name()), ".zip") {
			continue
		}
		p := filepath.Join(backupDir, de.Name())
		bi, err := inspect(p)
		if err != nil {
			continue
		}
		out = append(out, bi)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Created.Equal(out[j].Created) {
			return out[i].Created.After(out[j].Created)
		}
		return out[i].Path > out[j].Path
	})
	return out, nil
}

func inspect(archivePath string) (BackupInfo, error) {
	r, err := zip.OpenReader(archivePath)
	if err != nil {
		return BackupInfo{}, err
	}
	defer r.Close()
	st, err := os.Stat(archivePath)
	if err != nil {
		return BackupInfo{}, err
	}
	bi := BackupInfo{Path: archivePath, ArchiveSize: st.Size(), Created: st.ModTime().UTC()}
	for _, f := range r.File {
		if f.Name == ManifestName {
			data, err := readZipFile(f)
			if err != nil {
				return BackupInfo{}, err
			}
			var man backupManifest
			if err := json.Unmarshal(data, &man); err != nil {
				return BackupInfo{}, fmt.Errorf("%w: %v", ErrInvalidArchive, err)
			}
			bi.InstanceName, bi.Created = man.InstanceName, man.Created
			bi.FileCount, bi.TotalSize = man.FileCount, man.TotalSize
			return bi, nil
		}
	}
	return BackupInfo{}, fmt.Errorf("%w: no %s entry", ErrInvalidArchive, ManifestName)
}

// RestoreOptions gates Restore.
type RestoreOptions struct {
	Confirm   bool // must be set explicitly; nothing is written otherwise
	Overwrite bool // allow replacing files that already exist
}

// RestoreResult reports a completed restore.
type RestoreResult struct {
	Info         BackupInfo `json:"info"`
	FilesWritten int        `json:"files_written"`
}

// Restore extracts a backup's com.mojang/ entries into comMojangDir.
// All entries are validated (prefix + traversal) and conflicts collected
// before the first write, so a refused restore writes nothing.
func Restore(archivePath, comMojangDir string, opts RestoreOptions) (RestoreResult, error) {
	if !opts.Confirm {
		return RestoreResult{}, ErrNotConfirmed
	}
	r, err := zip.OpenReader(archivePath)
	if err != nil {
		return RestoreResult{}, err
	}
	defer r.Close()

	type pending struct {
		file *zip.File
		dest string
	}
	var todo []pending
	var conflicts []string
	hasManifest := false
	for _, f := range r.File {
		if f.Name == ManifestName {
			hasManifest = true
			continue
		}
		if strings.HasSuffix(f.Name, "/") {
			continue
		}
		if !strings.HasPrefix(f.Name, comMojangPrefix) {
			return RestoreResult{}, fmt.Errorf("%w: entry %q outside %s", ErrInvalidArchive, f.Name, comMojangPrefix)
		}
		rel := strings.TrimPrefix(f.Name, comMojangPrefix)
		dest, err := safeJoin(comMojangDir, rel)
		if err != nil {
			return RestoreResult{}, err
		}
		if _, err := os.Stat(dest); err == nil && !opts.Overwrite {
			conflicts = append(conflicts, rel)
		}
		todo = append(todo, pending{f, dest})
	}
	if !hasManifest {
		return RestoreResult{}, fmt.Errorf("%w: no %s entry", ErrInvalidArchive, ManifestName)
	}
	if len(conflicts) > 0 {
		return RestoreResult{}, fmt.Errorf("%w: %s", ErrConflict, strings.Join(conflicts, ", "))
	}
	for _, p := range todo {
		data, err := readZipFile(p.file)
		if err != nil {
			return RestoreResult{}, err
		}
		if err := fsx.WriteFileAtomic(p.dest, data, 0o644); err != nil {
			return RestoreResult{}, err
		}
	}
	bi, err := inspect(archivePath)
	if err != nil {
		return RestoreResult{}, err
	}
	return RestoreResult{Info: bi, FilesWritten: len(todo)}, nil
}

// Prune deletes all but the newest keep backups in backupDir and returns
// the removed paths. keep < 0 is treated as 0.
func Prune(backupDir string, keep int) ([]string, error) {
	if keep < 0 {
		keep = 0
	}
	backups, err := List(backupDir)
	if err != nil {
		return nil, err
	}
	if len(backups) <= keep {
		return nil, nil
	}
	var removed []string
	for _, b := range backups[keep:] {
		if err := os.Remove(b.Path); err != nil {
			return removed, err
		}
		removed = append(removed, b.Path)
	}
	return removed, nil
}

func sanitizeName(name string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		case r == ' ':
			b.WriteByte('-')
		}
	}
	return b.String()
}

// safeJoin joins rel under base, refusing absolute or traversing paths.
func safeJoin(base, rel string) (string, error) {
	if rel == "" || path.IsAbs(rel) || strings.Contains(rel, `\`) ||
		rel == ".." || strings.HasPrefix(rel, "../") || strings.Contains(rel, "/../") {
		return "", fmt.Errorf("%w: %q", ErrTraversal, rel)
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
