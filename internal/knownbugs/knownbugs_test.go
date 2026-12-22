package knownbugs

import "testing"

// Fixtures are synthetic (example.invalid) — not claims about real bugs.
func fixture() Matrix {
	return Matrix{Version: 1, Entries: []Entry{
		{ID: "example-a", Title: "Example A", Severity: SeverityWarning, Source: SourceCommunity,
			AffectedFrom: "1.21.0", AffectedTo: "1.21.50", URL: "https://example.invalid/a"},
		{ID: "example-b", Title: "Example B", Severity: SeverityCritical, Source: SourceCommunity,
			AffectedFrom: "1.20.0", FixedIn: "1.21.60"},
		{ID: "example-c", Title: "Example C", Severity: SeverityInfo, Source: SourceOfficial,
			AffectedFrom: "1.22.0"},
	}}
}

func TestSeedHasNoInventedBugs(t *testing.T) {
	if len(Seed().Entries) != 0 {
		t.Fatal("seed must not ship invented specific bugs")
	}
}

func TestLookupRangesAndOrder(t *testing.T) {
	m := fixture()
	got := m.Lookup("1.21.50")
	if len(got) != 2 || got[0].ID != "example-b" || got[1].ID != "example-a" {
		t.Fatalf("lookup 1.21.50 = %+v", got)
	}
	if got := m.Lookup("1.21.60"); len(got) != 0 {
		t.Fatalf("fixed version still matched: %+v", got)
	}
	if got := m.Lookup("v1.22.1"); len(got) != 1 || got[0].ID != "example-c" {
		t.Fatalf("lookup 1.22.1 = %+v", got)
	}
	if _, err := m.LookupE("not-a-version"); err == nil {
		t.Fatal("invalid version accepted")
	}
}

func TestParseValidateMerge(t *testing.T) {
	if _, err := ParseMatrix([]byte(`{"version":1,"entries":[{"id":"x","title":"X","severity":"bogus","source":"community"}]}`)); err == nil {
		t.Fatal("invalid severity accepted")
	}
	if _, err := ParseMatrix([]byte(`{"version":1,"entries":[
		{"id":"x","title":"X","severity":"info","source":"community"},
		{"id":"x","title":"Y","severity":"info","source":"community"}]}`)); err == nil {
		t.Fatal("duplicate id accepted")
	}
	merged := Merge(fixture(), Matrix{Version: 2, Entries: []Entry{
		{ID: "example-a", Title: "Example A2", Severity: SeverityInfo, Source: SourceOfficial},
		{ID: "example-d", Title: "Example D", Severity: SeverityInfo, Source: SourceCommunity},
	}})
	if merged.Version != 2 || len(merged.Entries) != 4 || merged.Entries[0].Title != "Example A2" {
		t.Fatalf("merge wrong: %+v", merged)
	}
	if CompareVersions("1.21.50", "1.21.5") <= 0 || CompareVersions("1.21", "1.21.0") != 0 {
		t.Fatal("version compare wrong")
	}
}
