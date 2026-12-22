package instancebackup

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

// Status is the outcome of one doctor check.
type Status string

const (
	StatusOK   Status = "ok"
	StatusWarn Status = "warn"
	StatusFail Status = "fail"
)

// FixID identifies an explicit, opt-in fix. Fixes run only through
// ApplyFix — Doctor itself never changes anything.
type FixID string

const (
	FixCreateInstanceDir FixID = "create_instance_dir"
	FixCreateComMojang   FixID = "create_com_mojang"
	FixCreateModsDir     FixID = "create_mods_dir"
	// FixReviewModManifest is advisory only: a human must look at the
	// broken manifest, so it is deliberately not in the fix registry.
	FixReviewModManifest FixID = "review_mod_manifest"
)

// Check is one doctor finding.
type Check struct {
	ID     string `json:"id"`
	Status Status `json:"status"`
	Path   string `json:"path,omitempty"`
	Detail string `json:"detail,omitempty"`
	// FixID is set when a fix exists; empty means no known fix.
	FixID FixID `json:"fix_id,omitempty"`
	// Fixable reports whether ApplyFix can perform FixID automatically.
	Fixable bool `json:"fixable"`
}

// DoctorConfig describes the instance layout to check.
type DoctorConfig struct {
	InstanceDir  string
	ComMojangDir string // defaults to InstanceDir/com.mojang when empty
	ModsDir      string // optional; mod manifest check skipped when empty
	// MinFreeBytes is the disk-space floor for the instance volume.
	// Zero means the default of 1 GiB.
	MinFreeBytes uint64
	// FreeBytes overrides free-space probing (tests).
	FreeBytes func(path string) (uint64, error)
}

func (c DoctorConfig) comMojang() string {
	if c.ComMojangDir != "" {
		return c.ComMojangDir
	}
	return filepath.Join(c.InstanceDir, "com.mojang")
}

func (c DoctorConfig) minFree() uint64 {
	if c.MinFreeBytes == 0 {
		return 1 << 30
	}
	return c.MinFreeBytes
}

// Doctor runs all checks and returns findings in a stable order. It is
// read-only: fixes happen only when the caller explicitly calls ApplyFix.
func Doctor(cfg DoctorConfig) []Check {
	var checks []Check
	checks = append(checks, dirCheck("instance_dir", cfg.InstanceDir, FixCreateInstanceDir))
	checks = append(checks, dirCheck("com_mojang", cfg.comMojang(), FixCreateComMojang))
	if cfg.ModsDir != "" {
		checks = append(checks, modsManifestChecks(cfg.ModsDir)...)
	}
	checks = append(checks, diskCheck(cfg))
	return checks
}

func dirCheck(id, dir string, fix FixID) Check {
	c := Check{ID: id, Path: dir}
	st, err := os.Stat(dir)
	switch {
	case err == nil && st.IsDir():
		c.Status = StatusOK
	case err == nil:
		c.Status, c.Detail = StatusFail, "path exists but is not a directory"
	default:
		c.Status, c.Detail = StatusFail, "directory does not exist"
		c.FixID, c.Fixable = fix, true
	}
	return c
}

// modsManifestChecks validates every <mods>/<mod>/manifest.json parses as
// JSON. A missing mods dir is a warning with a create fix; a broken
// manifest is a failure whose fix is advisory only.
func modsManifestChecks(modsDir string) []Check {
	st, err := os.Stat(modsDir)
	if err != nil || !st.IsDir() {
		return []Check{{
			ID: "mods_dir", Status: StatusWarn, Path: modsDir,
			Detail: "mods directory does not exist",
			FixID:  FixCreateModsDir, Fixable: true,
		}}
	}
	entries, err := os.ReadDir(modsDir)
	if err != nil {
		return []Check{{ID: "mods_manifest", Status: StatusFail, Path: modsDir, Detail: err.Error()}}
	}
	var checks []Check
	checked := 0
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		manifestPath := filepath.Join(modsDir, e.Name(), "manifest.json")
		data, err := os.ReadFile(manifestPath)
		if err != nil {
			continue // not every folder is a mod with a manifest
		}
		checked++
		var v any
		if err := json.Unmarshal(data, &v); err != nil {
			checks = append(checks, Check{
				ID: "mods_manifest", Status: StatusFail, Path: manifestPath,
				Detail: fmt.Sprintf("invalid JSON: %v", err),
				FixID:  FixReviewModManifest, Fixable: false,
			})
		}
	}
	if len(checks) == 0 {
		checks = append(checks, Check{
			ID: "mods_manifest", Status: StatusOK, Path: modsDir,
			Detail: fmt.Sprintf("%d mod manifest(s) valid", checked),
		})
	}
	return checks
}

func diskCheck(cfg DoctorConfig) Check {
	probe := cfg.FreeBytes
	if probe == nil {
		probe = freeBytes
	}
	// Probe the deepest existing ancestor so a missing instance dir still
	// yields a meaningful answer for its volume.
	target := cfg.InstanceDir
	for {
		if _, err := os.Stat(target); err == nil {
			break
		}
		parent := filepath.Dir(target)
		if parent == target {
			break
		}
		target = parent
	}
	c := Check{ID: "disk_space", Path: target}
	free, err := probe(target)
	if err != nil {
		c.Status, c.Detail = StatusWarn, fmt.Sprintf("could not probe free space: %v", err)
		return c
	}
	c.Detail = fmt.Sprintf("%d bytes free, floor %d", free, cfg.minFree())
	if free < cfg.minFree() {
		c.Status = StatusFail
	} else {
		c.Status = StatusOK
	}
	return c
}

// fixRegistry maps automatable fix IDs to their implementations. Advisory
// fixes (FixReviewModManifest) are intentionally absent.
var fixRegistry = map[FixID]func(DoctorConfig) error{
	FixCreateInstanceDir: func(cfg DoctorConfig) error {
		return os.MkdirAll(cfg.InstanceDir, 0o755)
	},
	FixCreateComMojang: func(cfg DoctorConfig) error {
		return os.MkdirAll(cfg.comMojang(), 0o755)
	},
	FixCreateModsDir: func(cfg DoctorConfig) error {
		if cfg.ModsDir == "" {
			return fmt.Errorf("%w: no mods dir configured", ErrUnknownFix)
		}
		return os.MkdirAll(cfg.ModsDir, 0o755)
	},
}

// FixableIDs lists the fix IDs ApplyFix can perform, sorted.
func FixableIDs() []FixID {
	ids := make([]FixID, 0, len(fixRegistry))
	for id := range fixRegistry {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// ApplyFix performs one explicit fix. It is the only way doctor findings
// change the filesystem; unknown or advisory IDs return ErrUnknownFix.
func ApplyFix(id FixID, cfg DoctorConfig) error {
	fn, ok := fixRegistry[id]
	if !ok {
		return fmt.Errorf("%w: %s", ErrUnknownFix, id)
	}
	return fn(cfg)
}
