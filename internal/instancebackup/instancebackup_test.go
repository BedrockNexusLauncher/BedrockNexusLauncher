package instancebackup

import (
	"archive/zip"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func makeComMojang(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "com.mojang")
	writeFile(t, filepath.Join(dir, "minecraftWorlds", "world1", "level.dat"), "LEVEL")
	writeFile(t, filepath.Join(dir, "resource_packs", "rp", "manifest.json"), "{}")
	writeFile(t, filepath.Join(dir, "cache", "junk.bin"), "JUNK")
	writeFile(t, filepath.Join(dir, "logs", "latest.log"), "LOG")
	writeFile(t, filepath.Join(dir, "debug.log"), "LOG2")
	return dir
}

func TestBackupListRestoreRoundtrip(t *testing.T) {
	src := makeComMojang(t)
	backupDir := filepath.Join(t.TempDir(), "backups")
	now := time.Date(2026, 12, 22, 12, 30, 45, 0, time.UTC)

	info, err := Backup(src, backupDir, BackupOptions{InstanceName: "My Instance", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(info.Path) != "My-Instance-20261222-123045.zip" {
		t.Fatalf("backup name: %s", info.Path)
	}
	if info.FileCount != 2 { // cache/, logs/, *.log excluded
		t.Fatalf("file count = %d, want 2", info.FileCount)
	}

	list, err := List(backupDir)
	if err != nil || len(list) != 1 || list[0].InstanceName != "My Instance" {
		t.Fatalf("list: %+v %v", list, err)
	}

	dest := filepath.Join(t.TempDir(), "com.mojang")
	if _, err := Restore(info.Path, dest, RestoreOptions{}); !errors.Is(err, ErrNotConfirmed) {
		t.Fatalf("unconfirmed restore err = %v", err)
	}
	res, err := Restore(info.Path, dest, RestoreOptions{Confirm: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.FilesWritten != 2 {
		t.Fatalf("files written = %d", res.FilesWritten)
	}
	got, err := os.ReadFile(filepath.Join(dest, "minecraftWorlds", "world1", "level.dat"))
	if err != nil || string(got) != "LEVEL" {
		t.Fatalf("restored content: %q %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(dest, "cache")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("cache was backed up/restored")
	}

	// Restore over existing files conflicts unless Overwrite.
	if _, err := Restore(info.Path, dest, RestoreOptions{Confirm: true}); !errors.Is(err, ErrConflict) {
		t.Fatalf("conflicting restore err = %v", err)
	}
	if _, err := Restore(info.Path, dest, RestoreOptions{Confirm: true, Overwrite: true}); err != nil {
		t.Fatalf("overwrite restore: %v", err)
	}
}

func TestRestoreTraversalRejected(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "evil.zip")
	f, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, _ := zw.Create(ManifestName)
	w.Write([]byte(`{"format_version":1}`))
	w, _ = zw.Create("com.mojang/../escape.txt")
	w.Write([]byte("x"))
	zw.Close()
	f.Close()

	dest := filepath.Join(dir, "com.mojang")
	if _, err := Restore(archive, dest, RestoreOptions{Confirm: true}); !errors.Is(err, ErrTraversal) {
		t.Fatalf("restore err = %v, want ErrTraversal", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "escape.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("traversal entry was written")
	}
}

func TestPruneRetention(t *testing.T) {
	src := makeComMojang(t)
	backupDir := filepath.Join(t.TempDir(), "backups")
	base := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 4; i++ {
		if _, err := Backup(src, backupDir, BackupOptions{
			InstanceName: "inst", Now: base.Add(time.Duration(i) * time.Hour),
		}); err != nil {
			t.Fatal(err)
		}
	}
	removed, err := Prune(backupDir, 2)
	if err != nil || len(removed) != 2 {
		t.Fatalf("prune removed %v, err %v", removed, err)
	}
	list, err := List(backupDir)
	if err != nil || len(list) != 2 {
		t.Fatalf("after prune: %d backups, err %v", len(list), err)
	}
	if !list[0].Created.After(list[1].Created) {
		t.Fatal("list not newest-first")
	}
}

func TestDoctorAndExplicitFixes(t *testing.T) {
	root := t.TempDir()
	cfg := DoctorConfig{
		InstanceDir: filepath.Join(root, "instance"),
		ModsDir:     filepath.Join(root, "instance", "mods"),
		FreeBytes:   func(string) (uint64, error) { return 1 << 40, nil },
	}
	checks := Doctor(cfg)
	byID := map[string]Check{}
	for _, c := range checks {
		byID[c.ID] = c
	}
	if byID["instance_dir"].Status != StatusFail || byID["instance_dir"].FixID != FixCreateInstanceDir || !byID["instance_dir"].Fixable {
		t.Fatalf("instance_dir check: %+v", byID["instance_dir"])
	}
	if byID["com_mojang"].FixID != FixCreateComMojang {
		t.Fatalf("com_mojang check: %+v", byID["com_mojang"])
	}
	if byID["mods_dir"].Status != StatusWarn || byID["mods_dir"].FixID != FixCreateModsDir {
		t.Fatalf("mods_dir check: %+v", byID["mods_dir"])
	}
	if byID["disk_space"].Status != StatusOK {
		t.Fatalf("disk_space check: %+v", byID["disk_space"])
	}
	// Doctor is read-only: nothing was created.
	if _, err := os.Stat(cfg.InstanceDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("doctor created directories (auto-fix!)")
	}

	// Explicit fixes only.
	for _, id := range []FixID{FixCreateInstanceDir, FixCreateComMojang, FixCreateModsDir} {
		if err := ApplyFix(id, cfg); err != nil {
			t.Fatalf("ApplyFix(%s): %v", id, err)
		}
	}
	if err := ApplyFix(FixReviewModManifest, cfg); !errors.Is(err, ErrUnknownFix) {
		t.Fatalf("advisory fix err = %v", err)
	}
	if err := ApplyFix("nope", cfg); !errors.Is(err, ErrUnknownFix) {
		t.Fatalf("unknown fix err = %v", err)
	}

	// Broken mod manifest: fail + advisory fix, never auto-fixed.
	writeFile(t, filepath.Join(cfg.ModsDir, "badmod", "manifest.json"), "{not json")
	writeFile(t, filepath.Join(cfg.ModsDir, "goodmod", "manifest.json"), `{"name":"ok"}`)
	checks = Doctor(cfg)
	found := false
	for _, c := range checks {
		if c.ID == "mods_manifest" && c.Status == StatusFail {
			found = true
			if c.FixID != FixReviewModManifest || c.Fixable {
				t.Fatalf("broken manifest check: %+v", c)
			}
		}
		if c.ID == "instance_dir" && c.Status != StatusOK {
			t.Fatalf("instance_dir after fix: %+v", c)
		}
	}
	if !found {
		t.Fatalf("broken manifest not reported: %+v", checks)
	}

	// Low disk space fails with no fix.
	cfg.FreeBytes = func(string) (uint64, error) { return 1024, nil }
	for _, c := range Doctor(cfg) {
		if c.ID == "disk_space" && (c.Status != StatusFail || c.FixID != "") {
			t.Fatalf("low disk check: %+v", c)
		}
	}
}
