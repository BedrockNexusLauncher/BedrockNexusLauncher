package storage

import (
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/apppath"
)

// snapshotFiles maps every file under root (relative path) to its content.
func snapshotFiles(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		out[rel] = string(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestMigrateIfNeededNonDestructiveAndIdempotent proves the Phase 4
// contract on temp dirs: the one-time migration moves the Bedrock Nexus
// legacy layout (%APPDATA%\<exe name>) to %APPDATA%\BedrockNexus +
// %LOCALAPPDATA%\BedrockNexus without deleting or altering any original
// file content, and a second start changes nothing.
func TestMigrateIfNeededNonDestructiveAndIdempotent(t *testing.T) {
	e := setup(t)
	seedLegacy(t, e.legacy, e.legacy)
	legacyConfig := `{"window_width":900,"future_key":"kept"}`
	write(t, filepath.Join(e.legacy, "config.json"), legacyConfig)
	write(t, filepath.Join(e.legacy, "versions", "A", "LargeLogo.ico"), "ico")
	write(t, filepath.Join(e.legacy, "versions", "A", ".levilauncher-xbox-auth-key-v1"), "patched\n")

	root := filepath.Dir(e.roaming)
	before := snapshotFiles(t, root)

	outcome, err := MigrateIfNeeded()
	if err != nil || outcome != Migrated {
		t.Fatalf("MigrateIfNeeded = %v, %v; want Migrated", outcome, err)
	}
	if apppath.LegacyMode() != "" {
		t.Fatalf("legacy mode still set: %q", apppath.LegacyMode())
	}

	// New layout locations.
	local := filepath.Join(e.local, "BedrockNexus")
	for path, want := range map[string]string{
		filepath.Join(e.roaming, "BedrockNexus", "config.json"):                              "", // checked below
		filepath.Join(local, "Instances", "A", "version.json"):                               `{"name":"A"}`,
		filepath.Join(local, "Instances", "A", "Minecraft.Windows.exe"):                      "exe",
		filepath.Join(local, "Instances", "A", "LargeLogo.ico"):                              "ico",
		filepath.Join(local, "Instances", "A", ".levilauncher-xbox-auth-key-v1"):             "patched\n",
		filepath.Join(local, "Backups", "Worlds", "W", "W_1.mcworld"):                        "world",
		filepath.Join(local, "Backups", "Instances", "A", "A_1.zip"):                         "zip",
		filepath.Join(local, "Cache", "Installers", "1.21.msixvc"):                           "pkg",
		filepath.Join(local, "Cache", "Updates", "1.0.8.zip"):                                "update",
		filepath.Join(local, "Accounts", "device.dpapi"):                                     "device",
		filepath.Join(local, "WebView2", "EBWebView", "Default", "Local Storage", "leveldb"): "storage",
		filepath.Join(local, "Logs", "startup.log"):                                          "old log",
		filepath.Join(local, "Cache", "gamertags.json"):                                      `{"1":"Steve"}`,
		filepath.Join(local, "Cache", "gdk-pending-versions.json"):                           `[]`,
		filepath.Join(e.legacy, "config.migrated.json"):                                      legacyConfig,
	} {
		if want == "" {
			continue
		}
		if got := read(t, path); got != want {
			t.Errorf("%s = %q, want %q", path, got, want)
		}
	}
	cfg := readJSON(t, apppath.ConfigPath())
	if cfg["window_width"] != float64(900) || cfg["future_key"] != "kept" {
		t.Errorf("migrated config = %v", cfg)
	}
	if _, ok := cfg["base_root"]; ok {
		t.Errorf("default data root got base_root: %v", cfg)
	}

	// Non-destructive: every original file's content still exists somewhere
	// under the temp root (moved, copied or retired — never deleted).
	after := snapshotFiles(t, root)
	contents := map[string]bool{}
	for _, c := range after {
		contents[c] = true
	}
	for rel, c := range before {
		if rel == filepath.Join("Roaming", filepath.Base(e.legacy), "config.json") {
			continue // retired as config.migrated.json, checked above
		}
		if !contents[c] {
			t.Errorf("original file %s (content %q) is gone after migration", rel, c)
		}
	}
	if exists(filepath.Join(e.legacy, "config.json")) {
		t.Error("legacy config.json not retired; a later start would migrate again")
	}

	// Idempotent: a second start is Current and changes no file.
	outcome, err = MigrateIfNeeded()
	if err != nil || outcome != Current {
		t.Fatalf("second MigrateIfNeeded = %v, %v; want Current", outcome, err)
	}
	again := snapshotFiles(t, root)
	if len(again) != len(after) {
		t.Fatalf("second start changed file count: %d -> %d", len(after), len(again))
	}
	var changed []string
	for rel, c := range after {
		if again[rel] != c {
			changed = append(changed, rel)
		}
	}
	sort.Strings(changed)
	if len(changed) != 0 {
		t.Errorf("second start changed files: %v", changed)
	}
}

// TestMigrateIfNeededOfflineCustomRootFallsBackToLegacy: a custom data
// folder that is not available (drive unplugged) must not block launch or
// touch anything; the launcher runs on the legacy layout and retries at
// the next start.
func TestMigrateIfNeededOfflineCustomRootFallsBackToLegacy(t *testing.T) {
	e := setup(t)
	seedLegacy(t, e.legacy, e.legacy)
	offline := filepath.Join(filepath.Dir(e.roaming), "offline-drive", "BedrockData")
	write(t, filepath.Join(e.legacy, "config.json"), `{"base_root":`+quote(offline)+`,"window_width":900}`)

	root := filepath.Dir(e.roaming)
	before := snapshotFiles(t, root)

	outcome, err := MigrateIfNeeded()
	if outcome != Legacy || err == nil {
		t.Fatalf("MigrateIfNeeded = %v, %v; want Legacy with a logged error", outcome, err)
	}
	if apppath.LegacyMode() != e.legacy {
		t.Fatalf("LegacyMode = %q, want %q", apppath.LegacyMode(), e.legacy)
	}
	if got := apppath.ConfigPath(); got != filepath.Join(e.legacy, "config.json") {
		t.Errorf("legacy-mode ConfigPath = %s", got)
	}
	if dir, derr := apppath.VersionsDir(); derr != nil || dir != filepath.Join(e.legacy, "versions") {
		t.Errorf("legacy-mode VersionsDir = %s, %v", dir, derr)
	}

	// Nothing was moved, renamed or deleted (the lock/record area under
	// Local may gain the migration lock file only).
	after := snapshotFiles(t, root)
	for rel, c := range before {
		if after[rel] != c {
			t.Errorf("offline fallback changed %s", rel)
		}
	}
	if exists(apppath.MigrationJournalPath()) {
		t.Error("journal left behind after fallback")
	}
}
