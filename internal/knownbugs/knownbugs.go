// Package knownbugs holds the known-bug / compatibility matrix shown for a
// game version (mcpelauncher-style): structured entries with an affected
// version range, severity, source and workaround, looked up by version.
//
// The seed is intentionally EMPTY of specific bugs: entries must come from a
// reviewed data file (community/official reports), never invented in code.
// Seed() + ParseMatrix + Merge are the mechanism; shipping data is a
// separate, reviewed change.
package knownbugs

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

type Severity string

const (
	SeverityInfo     Severity = "info"
	SeverityWarning  Severity = "warning"
	SeverityCritical Severity = "critical"
)

func (s Severity) rank() int {
	switch s {
	case SeverityCritical:
		return 3
	case SeverityWarning:
		return 2
	default:
		return 1
	}
}

// Source records where an entry came from so the UI can label trust level.
type Source string

const (
	SourceCommunity Source = "community"
	SourceOfficial  Source = "official"
	SourceLauncher  Source = "launcher"
)

// Entry is one known bug. AffectedFrom/AffectedTo are inclusive dotted
// numeric game versions ("1.21.50"); empty means open-ended. FixedIn, when
// set, excludes that version and later even if AffectedTo is empty.
type Entry struct {
	ID           string   `json:"id"`
	Title        string   `json:"title"`
	Description  string   `json:"description,omitempty"`
	Severity     Severity `json:"severity"`
	Source       Source   `json:"source"`
	AffectedFrom string   `json:"affectedFrom,omitempty"`
	AffectedTo   string   `json:"affectedTo,omitempty"`
	FixedIn      string   `json:"fixedIn,omitempty"`
	Workaround   string   `json:"workaround,omitempty"`
	URL          string   `json:"url,omitempty"`
}

// Matrix is a versioned set of entries (the on-disk / bundled data shape).
type Matrix struct {
	Version int     `json:"version"`
	Entries []Entry `json:"entries"`
}

// Seed returns the built-in matrix: structure only, no specific bugs.
func Seed() Matrix { return Matrix{Version: 1, Entries: []Entry{}} }

// ParseMatrix parses and validates a matrix document.
func ParseMatrix(data []byte) (Matrix, error) {
	var m Matrix
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return Matrix{}, fmt.Errorf("knownbugs: parse: %w", err)
	}
	if err := m.Validate(); err != nil {
		return Matrix{}, err
	}
	return m, nil
}

func (m Matrix) Validate() error {
	seen := map[string]bool{}
	for _, e := range m.Entries {
		if strings.TrimSpace(e.ID) == "" || strings.TrimSpace(e.Title) == "" {
			return fmt.Errorf("knownbugs: entry with empty id/title: %+v", e)
		}
		if seen[e.ID] {
			return fmt.Errorf("knownbugs: duplicate entry id %q", e.ID)
		}
		seen[e.ID] = true
		switch e.Severity {
		case SeverityInfo, SeverityWarning, SeverityCritical:
		default:
			return fmt.Errorf("knownbugs: entry %q: invalid severity %q", e.ID, e.Severity)
		}
		switch e.Source {
		case SourceCommunity, SourceOfficial, SourceLauncher:
		default:
			return fmt.Errorf("knownbugs: entry %q: invalid source %q", e.ID, e.Source)
		}
		for _, v := range []string{e.AffectedFrom, e.AffectedTo, e.FixedIn} {
			if v != "" {
				if _, err := parseVersion(v); err != nil {
					return fmt.Errorf("knownbugs: entry %q: %w", e.ID, err)
				}
			}
		}
		if e.AffectedFrom != "" && e.AffectedTo != "" &&
			CompareVersions(e.AffectedFrom, e.AffectedTo) > 0 {
			return fmt.Errorf("knownbugs: entry %q: affectedFrom after affectedTo", e.ID)
		}
	}
	return nil
}

// Merge returns base with overlay entries replacing same-ID entries and new
// IDs appended (e.g. a downloaded community matrix over the seed).
func Merge(base, overlay Matrix) Matrix {
	out := Matrix{Version: overlay.Version, Entries: append([]Entry(nil), base.Entries...)}
	if out.Version == 0 {
		out.Version = base.Version
	}
	index := map[string]int{}
	for i, e := range out.Entries {
		index[e.ID] = i
	}
	for _, e := range overlay.Entries {
		if i, ok := index[e.ID]; ok {
			out.Entries[i] = e
		} else {
			index[e.ID] = len(out.Entries)
			out.Entries = append(out.Entries, e)
		}
	}
	return out
}

// Lookup returns entries affecting gameVersion, most severe first.
// An unparseable version yields no entries; use LookupE to surface that.
func (m Matrix) Lookup(gameVersion string) []Entry {
	entries, _ := m.LookupE(gameVersion)
	return entries
}

func (m Matrix) LookupE(gameVersion string) ([]Entry, error) {
	if _, err := parseVersion(gameVersion); err != nil {
		return nil, err
	}
	var out []Entry
	for _, e := range m.Entries {
		if e.AffectedFrom != "" && CompareVersions(gameVersion, e.AffectedFrom) < 0 {
			continue
		}
		if e.AffectedTo != "" && CompareVersions(gameVersion, e.AffectedTo) > 0 {
			continue
		}
		if e.FixedIn != "" && CompareVersions(gameVersion, e.FixedIn) >= 0 {
			continue
		}
		out = append(out, e)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Severity.rank() != out[j].Severity.rank() {
			return out[i].Severity.rank() > out[j].Severity.rank()
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// parseVersion parses dotted numeric versions ("v1.21.50.7"); a trailing
// "-suffix" is ignored for ordering (preview builds share the base number).
func parseVersion(v string) ([]uint64, error) {
	s := strings.TrimSpace(v)
	s = strings.TrimPrefix(s, "v")
	if i := strings.IndexByte(s, '-'); i >= 0 {
		s = s[:i]
	}
	if s == "" {
		return nil, fmt.Errorf("knownbugs: empty version")
	}
	parts := strings.Split(s, ".")
	out := make([]uint64, len(parts))
	for i, p := range parts {
		n, err := strconv.ParseUint(p, 10, 32)
		if err != nil {
			return nil, fmt.Errorf("knownbugs: invalid version %q", v)
		}
		out[i] = n
	}
	return out, nil
}

// CompareVersions returns -1/0/+1. Invalid versions compare as zero parts;
// callers that care validate first (LookupE / Validate do).
func CompareVersions(a, b string) int {
	av, _ := parseVersion(a)
	bv, _ := parseVersion(b)
	for i := 0; i < len(av) || i < len(bv); i++ {
		var x, y uint64
		if i < len(av) {
			x = av[i]
		}
		if i < len(bv) {
			y = bv[i]
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}
