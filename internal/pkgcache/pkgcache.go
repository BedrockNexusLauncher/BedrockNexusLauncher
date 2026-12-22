// Package pkgcache is the retention policy for the downloaded-package
// cache (game packages kept after install so a reinstall or repair does
// not re-download gigabytes), the install-without-launch flag, and
// resolving a "latest" version spec to a concrete version.
//
// The cache directory holds one entry per downloaded package: a file
// (e.g. a .msixvc/.appx) or a directory. An entry is in use while a marker
// file "<entry name>.inuse" sits beside it; in-use entries are never
// pruned and do not count against the policy limits, because something
// (an install in flight, a running instance) is holding them.
package pkgcache

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// InUseSuffix marks an entry as in use: entry "pkg.msixvc" is held while
// "pkg.msixvc.inuse" exists beside it.
const InUseSuffix = ".inuse"

// Policy bounds the cache. A zero field disables that limit. The limits
// combine: an entry is pruned when it violates any of them (beyond the
// newest Keep, older than MaxAge, or pushing the cache over MaxBytes),
// oldest first. In-use entries are exempt from all three.
type Policy struct {
	// Keep is how many of the newest entries to retain.
	Keep int
	// MaxAge prunes entries last modified longer ago than this.
	MaxAge time.Duration
	// MaxBytes caps the total size of retained entries.
	MaxBytes int64
}

// Entry is one cached package.
type Entry struct {
	Path    string
	Name    string
	Size    int64 // bytes; recursive for directories
	ModTime time.Time
	InUse   bool
}

// Scan lists the cache entries in dir (top level only; a directory entry's
// size is recursive). Marker files are not entries. A missing directory
// scans as empty.
func Scan(dir string) ([]Entry, error) {
	items, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	entries := []Entry{}
	for _, item := range items {
		name := item.Name()
		if strings.HasSuffix(name, InUseSuffix) {
			continue
		}
		path := filepath.Join(dir, name)
		info, err := item.Info()
		if err != nil {
			continue // vanished mid-scan; not ours to prune
		}
		size := info.Size()
		if item.IsDir() {
			size = 0
			_ = filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					if fi, err := d.Info(); err == nil {
						size += fi.Size()
					}
				}
				return nil
			})
		}
		entries = append(entries, Entry{
			Path:    path,
			Name:    name,
			Size:    size,
			ModTime: info.ModTime(),
			InUse:   IsInUse(path),
		})
	}
	return entries, nil
}

// IsInUse reports whether entry path is held by an in-use marker.
func IsInUse(path string) bool {
	_, err := os.Stat(path + InUseSuffix)
	return err == nil
}

// MarkInUse holds the entry at path against pruning until the returned
// release function is called. Marking twice is fine; each release removes
// the marker, so callers must not release another holder's mark — hold it
// for exactly the span the entry is being read or installed from.
func MarkInUse(path string) (release func() error, err error) {
	marker := path + InUseSuffix
	if err := os.WriteFile(marker, []byte{}, 0o644); err != nil {
		return nil, err
	}
	return func() error {
		err := os.Remove(marker)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}, nil
}

// Plan returns the entries Prune would remove under p at now, oldest
// first, without touching the disk — for a "this will free X" preview.
func Plan(dir string, p Policy, now time.Time) ([]Entry, error) {
	entries, err := Scan(dir)
	if err != nil {
		return nil, err
	}
	return plan(entries, p, now), nil
}

func plan(entries []Entry, p Policy, now time.Time) []Entry {
	// Newest first; name breaks ties so the plan is deterministic.
	sort.Slice(entries, func(i, j int) bool {
		if !entries[i].ModTime.Equal(entries[j].ModTime) {
			return entries[i].ModTime.After(entries[j].ModTime)
		}
		return entries[i].Name < entries[j].Name
	})

	remove := map[string]bool{}
	var retained []Entry
	kept := 0
	for _, e := range entries {
		if e.InUse {
			continue // exempt: never pruned, never counted
		}
		switch {
		case p.MaxAge > 0 && now.Sub(e.ModTime) > p.MaxAge:
			remove[e.Path] = true
		case p.Keep > 0 && kept >= p.Keep:
			remove[e.Path] = true
		default:
			kept++
			retained = append(retained, e)
		}
	}
	if p.MaxBytes > 0 {
		var total int64
		for _, e := range retained {
			total += e.Size
		}
		// retained is newest-first, so prune from its tail.
		for i := len(retained) - 1; i >= 0 && total > p.MaxBytes; i-- {
			remove[retained[i].Path] = true
			total -= retained[i].Size
		}
	}

	out := []Entry{}
	for _, e := range entries {
		if remove[e.Path] {
			out = append(out, e)
		}
	}
	// Oldest first for reporting.
	sort.Slice(out, func(i, j int) bool {
		if !out[i].ModTime.Equal(out[j].ModTime) {
			return out[i].ModTime.Before(out[j].ModTime)
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// Prune removes the entries Plan selects and returns them (oldest first).
// A removal failure stops the prune and reports what was already removed.
func Prune(dir string, p Policy, now time.Time) ([]Entry, error) {
	victims, err := Plan(dir, p, now)
	if err != nil {
		return nil, err
	}
	removed := []Entry{}
	for _, e := range victims {
		if IsInUse(e.Path) {
			continue // became held between plan and removal
		}
		if err := os.RemoveAll(e.Path); err != nil {
			return removed, fmt.Errorf("prune %s: %w", e.Path, err)
		}
		removed = append(removed, e)
	}
	return removed, nil
}

// InstallOptions carries how an install should finish. The zero value
// installs without launching — the safe default for a queued or
// background install.
type InstallOptions struct {
	// LaunchAfterInstall starts the game/instance once the install
	// completes. False means install only.
	LaunchAfterInstall bool
}

// InstallOnly is the install-without-launch flag: download and install,
// do not start anything.
func InstallOnly() InstallOptions { return InstallOptions{LaunchAfterInstall: false} }

// InstallAndLaunch installs and then launches.
func InstallAndLaunch() InstallOptions { return InstallOptions{LaunchAfterInstall: true} }

// ShouldLaunch reports whether the install should be followed by a launch.
func (o InstallOptions) ShouldLaunch() bool { return o.LaunchAfterInstall }

// ErrNoVersions reports that no usable version was in the list.
var ErrNoVersions = errors.New("ERR_NO_VERSIONS: no usable version to resolve")

// IsLatestSpec reports whether spec asks for the newest version
// ("latest", any case, surrounding space ignored; empty counts too, as an
// unset version field means latest in the install UI).
func IsLatestSpec(spec string) bool {
	s := strings.ToLower(strings.TrimSpace(spec))
	return s == "" || s == "latest"
}

// ResolveLatest returns the newest concrete version from versions.
// Versions are compared Bedrock-style: dotted numeric components compared
// numerically ("1.21.50.07" < "1.21.114.1", "1.26.60" > "1.26.9"), a
// leading "v" is ignored, missing components count as 0, and a
// pre-release suffix ("1.21.50-beta") sorts before the plain release.
// Unparseable entries are skipped; the returned string is the entry as
// given, so it can be shown and stored verbatim.
func ResolveLatest(versions []string) (string, error) {
	best := ""
	var bestKey versionKey
	for _, v := range versions {
		key, ok := parseVersion(v)
		if !ok {
			continue
		}
		if best == "" || key.compare(bestKey) > 0 {
			best, bestKey = strings.TrimSpace(v), key
		}
	}
	if best == "" {
		return "", ErrNoVersions
	}
	return best, nil
}

// ResolveVersion resolves spec against versions: a "latest" spec (see
// IsLatestSpec) becomes the newest concrete version; any other spec is
// returned as given (trimmed).
func ResolveVersion(spec string, versions []string) (string, error) {
	if !IsLatestSpec(spec) {
		return strings.TrimSpace(spec), nil
	}
	return ResolveLatest(versions)
}

type versionKey struct {
	parts      []int64
	prerelease string // "" for a plain release, which outranks any suffix
}

func parseVersion(v string) (versionKey, bool) {
	s := strings.TrimSpace(v)
	s = strings.TrimPrefix(strings.TrimPrefix(s, "v"), "V")
	if s == "" {
		return versionKey{}, false
	}
	if i := strings.Index(s, "+"); i >= 0 {
		s = s[:i] // build metadata does not order versions
	}
	var key versionKey
	if i := strings.Index(s, "-"); i >= 0 {
		key.prerelease = strings.ToLower(s[i+1:])
		s = s[:i]
		if key.prerelease == "" {
			return versionKey{}, false
		}
	}
	for _, part := range strings.Split(s, ".") {
		n, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
		if err != nil || n < 0 {
			return versionKey{}, false
		}
		key.parts = append(key.parts, n)
	}
	if len(key.parts) == 0 {
		return versionKey{}, false
	}
	return key, true
}

func (a versionKey) compare(b versionKey) int {
	n := max(len(a.parts), len(b.parts))
	for i := 0; i < n; i++ {
		var x, y int64
		if i < len(a.parts) {
			x = a.parts[i]
		}
		if i < len(b.parts) {
			y = b.parts[i]
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	switch {
	case a.prerelease == b.prerelease:
		return 0
	case a.prerelease == "":
		return 1 // release outranks pre-release
	case b.prerelease == "":
		return -1
	default:
		return strings.Compare(a.prerelease, b.prerelease)
	}
}
