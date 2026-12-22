package shaders

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	json "github.com/goccy/go-json"
)

// backupEntry records one game material file as it was before a shader was
// enabled, so disabling restores the exact pre-enable state.
type backupEntry struct {
	File string `json:"file"`
	// Existed is false when the shader added a file vanilla did not have;
	// restoring deletes it again.
	Existed bool `json:"existed"`
	// VanillaSHA256 is the hash of the backed-up copy ("" when !Existed).
	VanillaSHA256 string `json:"vanillaSha256,omitempty"`
	// ShaderSHA256 is the installed shader file's hash, used to detect
	// game files changed by something else while the shader was active.
	ShaderSHA256 string `json:"shaderSha256"`
	// PreexistingIdentical means the game file already equalled the shader
	// file before enabling; restoring leaves it in place.
	PreexistingIdentical bool `json:"preexistingIdentical,omitempty"`
}

type backupManifest struct {
	Owner   string        `json:"owner"`
	Entries []backupEntry `json:"entries"`
}

func backupDir(instanceDir string) string {
	return filepath.Join(shadersDir(instanceDir), backupDirName)
}

func readBackup(instanceDir string) (backupManifest, bool) {
	b, err := os.ReadFile(filepath.Join(backupDir(instanceDir), backupFileName))
	if err != nil {
		return backupManifest{}, false
	}
	var bm backupManifest
	if json.Unmarshal(b, &bm) != nil {
		return backupManifest{}, false
	}
	return bm, true
}

func writeBackup(instanceDir string, bm backupManifest) string {
	if err := os.MkdirAll(backupDir(instanceDir), 0755); err != nil {
		return ErrWrite
	}
	b, err := json.MarshalIndent(bm, "", "  ")
	if err != nil || writeFileAtomic(filepath.Join(backupDir(instanceDir), backupFileName), b) != nil {
		return ErrWrite
	}
	return ""
}

// SetEnabled toggles a staged shader. Enabling first disables any other
// active shader. Disabling restores the backed-up vanilla files and
// verifies them; if a game file was changed by something else meanwhile
// (e.g. a game update) it refuses with ErrModified and changes nothing —
// RestoreVanilla with force is the explicit override.
func (m *Manager) SetEnabled(instance, name string, enabled bool) string {
	idir, code := m.instanceDir(instance)
	if code != "" {
		return code
	}
	if !validName(strings.TrimSpace(name)) {
		return ErrInvalidName
	}
	return m.setEnabled(idir, strings.TrimSpace(name), enabled, false)
}

func (m *Manager) setEnabled(idir, name string, enabled, force bool) string {
	dir := filepath.Join(shadersDir(idir), name)
	st, ok := readState(dir)
	if !ok {
		return ErrNotInstalled
	}
	if enabled {
		return m.enable(idir, dir, st)
	}
	if !st.Enabled {
		return ""
	}
	if _, code := m.restore(idir, force); code != "" {
		return code
	}
	return ""
}

func (m *Manager) enable(idir, dir string, st shaderState) string {
	gameDir := gameMaterialsDir(idir)
	if fi, err := os.Stat(gameDir); err != nil || !fi.IsDir() {
		return ErrNoGameDir
	}
	// One active shader: restore whoever is active (or a leftover backup
	// from an interrupted enable) before backing up vanilla for this one.
	if bm, ok := readBackup(idir); ok && bm.Owner != st.Name {
		if _, code := m.restore(idir, false); code != "" {
			return code
		}
	} else if !ok {
		for _, other := range m.enabledNames(idir) {
			if other != st.Name {
				if code := m.setEnabled(idir, other, false, false); code != "" {
					return code
				}
			}
		}
	}
	bm, hasBackup := readBackup(idir)
	if !hasBackup {
		bm = backupManifest{Owner: st.Name}
	}
	recorded := map[string]bool{}
	for _, e := range bm.Entries {
		recorded[strings.ToLower(e.File)] = true
	}
	// Back up every file this shader will replace that is not recorded yet.
	// Recorded entries are never overwritten: they hold the true vanilla.
	for _, ms := range st.Materials {
		if recorded[strings.ToLower(ms.File)] {
			continue
		}
		entry := backupEntry{File: ms.File, ShaderSHA256: ms.SHA256}
		dest := filepath.Join(gameDir, ms.File)
		if data, err := os.ReadFile(dest); err == nil {
			h, herr := hashFile(dest)
			if herr != nil {
				return ErrWrite
			}
			entry.Existed = true
			entry.VanillaSHA256 = h
			if h == ms.SHA256 {
				entry.PreexistingIdentical = true
			} else {
				if err := os.MkdirAll(backupDir(idir), 0755); err != nil ||
					writeFileAtomic(filepath.Join(backupDir(idir), ms.File), data) != nil {
					return ErrWrite
				}
			}
		} else if !os.IsNotExist(err) {
			return ErrWrite
		}
		bm.Entries = append(bm.Entries, entry)
	}
	sort.Slice(bm.Entries, func(i, j int) bool { return bm.Entries[i].File < bm.Entries[j].File })
	if code := writeBackup(idir, bm); code != "" {
		return code
	}
	// Install, verifying each file; roll back to vanilla on any failure.
	for _, ms := range st.Materials {
		data, err := os.ReadFile(filepath.Join(dir, "renderer", "materials", ms.File))
		if err != nil {
			_, _ = m.restore(idir, true)
			return ErrWrite
		}
		dest := filepath.Join(gameDir, ms.File)
		if writeFileAtomic(dest, data) != nil {
			_, _ = m.restore(idir, true)
			return ErrWrite
		}
		if h, err := hashFile(dest); err != nil || h != ms.SHA256 {
			_, _ = m.restore(idir, true)
			return ErrVerify
		}
	}
	st.Enabled = true
	return writeState(dir, st)
}

func (m *Manager) enabledNames(idir string) []string {
	entries, err := os.ReadDir(shadersDir(idir))
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if st, ok := readState(filepath.Join(shadersDir(idir), e.Name())); ok && st.Enabled {
			out = append(out, st.Name)
		}
	}
	return out
}

// RestoreVanilla removes the active shader's materials from the game dir,
// puts the backed-up vanilla files back, verifies every file by hash (or
// absence), and clears the enabled state and backup. Staged packs stay
// available for re-enabling; Uninstall removes a pack entirely.
// With force=false it refuses (ErrModified, nothing changed) when a game
// file no longer matches either the shader or the vanilla hash.
func (m *Manager) RestoreVanilla(instance string, force bool) (RestoreReport, string) {
	idir, code := m.instanceDir(instance)
	if code != "" {
		return RestoreReport{}, code
	}
	return m.restore(idir, force)
}

func (m *Manager) restore(idir string, force bool) (RestoreReport, string) {
	report := RestoreReport{Restored: []string{}, Removed: []string{}}
	bm, ok := readBackup(idir)
	if !ok {
		// No backup: vanilla unless a state file claims enabled, which
		// means the backup was lost — never guess-delete game files.
		if names := m.enabledNames(idir); len(names) > 0 {
			report.WasEnabled = names[0]
			return report, ErrBackupMissing
		}
		report.Verified = true
		return report, ""
	}
	report.WasEnabled = bm.Owner
	gameDir := gameMaterialsDir(idir)
	// Pre-check everything before mutating anything.
	for _, e := range bm.Entries {
		if !validMaterialFile(e.File) {
			return report, ErrBackupMissing
		}
		if e.Existed && !e.PreexistingIdentical {
			h, err := hashFile(filepath.Join(backupDir(idir), e.File))
			if err != nil || h != e.VanillaSHA256 {
				return report, ErrBackupMissing
			}
		}
		if !force {
			h, err := hashFile(filepath.Join(gameDir, e.File))
			if err == nil && h != e.ShaderSHA256 && h != e.VanillaSHA256 {
				return report, ErrModified
			}
		}
	}
	for _, e := range bm.Entries {
		dest := filepath.Join(gameDir, e.File)
		switch {
		case e.PreexistingIdentical:
			// Was already identical before enabling; leaving it restores
			// the pre-enable state. Recreate from the staged copy if gone.
			if _, err := os.Stat(dest); os.IsNotExist(err) {
				data, err := os.ReadFile(filepath.Join(shadersDir(idir), bm.Owner,
					"renderer", "materials", e.File))
				if err != nil || writeFileAtomic(dest, data) != nil {
					return report, ErrWrite
				}
			}
			report.Restored = append(report.Restored, e.File)
		case e.Existed:
			data, err := os.ReadFile(filepath.Join(backupDir(idir), e.File))
			if err != nil || writeFileAtomic(dest, data) != nil {
				return report, ErrWrite
			}
			report.Restored = append(report.Restored, e.File)
		default:
			if err := os.Remove(dest); err != nil && !os.IsNotExist(err) {
				return report, ErrWrite
			}
			report.Removed = append(report.Removed, e.File)
		}
	}
	// Verify the result before dropping the backup.
	for _, e := range bm.Entries {
		dest := filepath.Join(gameDir, e.File)
		if e.Existed {
			h, err := hashFile(dest)
			if err != nil || h != e.VanillaSHA256 {
				return report, ErrVerify
			}
		} else if _, err := os.Stat(dest); !os.IsNotExist(err) {
			return report, ErrVerify
		}
	}
	report.Verified = true
	if dir := filepath.Join(shadersDir(idir), bm.Owner); validName(bm.Owner) {
		if st, ok := readState(dir); ok && st.Enabled {
			st.Enabled = false
			if code := writeState(dir, st); code != "" {
				return report, code
			}
		}
	}
	if err := os.RemoveAll(backupDir(idir)); err != nil {
		return report, ErrWrite
	}
	return report, ""
}

func validMaterialFile(file string) bool {
	return file == filepath.Base(file) && !strings.ContainsAny(file, `/\`) &&
		strings.HasSuffix(strings.ToLower(file), ".material.bin")
}

// Uninstall removes a staged shader pack. An enabled shader is first
// restored to vanilla; a refusal there (ErrModified/ErrBackupMissing)
// leaves everything untouched.
func (m *Manager) Uninstall(instance, name string) string {
	idir, code := m.instanceDir(instance)
	if code != "" {
		return code
	}
	name = strings.TrimSpace(name)
	if !validName(name) {
		return ErrInvalidName
	}
	dir := filepath.Join(shadersDir(idir), name)
	st, ok := readState(dir)
	if !ok {
		return ErrNotInstalled
	}
	if st.Enabled {
		if code := m.setEnabled(idir, name, false, false); code != "" {
			return code
		}
	}
	if err := os.RemoveAll(dir); err != nil {
		return ErrWrite
	}
	return ""
}
