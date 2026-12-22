package pkgcache

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

func writeEntry(t *testing.T, dir, name string, size int, age time.Duration) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
	mt := now.Add(-age)
	if err := os.Chtimes(path, mt, mt); err != nil {
		t.Fatal(err)
	}
	return path
}

func names(entries []Entry) []string {
	out := []string{}
	for _, e := range entries {
		out = append(out, e.Name)
	}
	return out
}

func TestPruneKeepN(t *testing.T) {
	dir := t.TempDir()
	writeEntry(t, dir, "a.msixvc", 10, 4*time.Hour)
	writeEntry(t, dir, "b.msixvc", 10, 3*time.Hour)
	writeEntry(t, dir, "c.msixvc", 10, 2*time.Hour)
	writeEntry(t, dir, "d.msixvc", 10, time.Hour)

	removed, err := Prune(dir, Policy{Keep: 2}, now)
	if err != nil {
		t.Fatal(err)
	}
	if got := names(removed); len(got) != 2 || got[0] != "a.msixvc" || got[1] != "b.msixvc" {
		t.Fatalf("removed = %v, want [a b] oldest first", got)
	}
	left, _ := Scan(dir)
	if len(left) != 2 {
		t.Fatalf("left = %v", names(left))
	}
}

func TestPruneMaxAgeAndMaxBytes(t *testing.T) {
	dir := t.TempDir()
	writeEntry(t, dir, "old.msixvc", 10, 40*24*time.Hour)
	writeEntry(t, dir, "mid.msixvc", 100, 2*time.Hour)
	writeEntry(t, dir, "new.msixvc", 100, time.Hour)

	// Age alone removes only the 40-day entry.
	plan, err := Plan(dir, Policy{MaxAge: 30 * 24 * time.Hour}, now)
	if err != nil || len(plan) != 1 || plan[0].Name != "old.msixvc" {
		t.Fatalf("age plan = %v err=%v", names(plan), err)
	}
	// Bytes alone: 210 total, cap 150 -> oldest goes first, then mid.
	plan, err = Plan(dir, Policy{MaxBytes: 150}, now)
	if err != nil || len(plan) != 2 || plan[0].Name != "old.msixvc" || plan[1].Name != "mid.msixvc" {
		t.Fatalf("bytes plan = %v err=%v", names(plan), err)
	}
	// Plan must not delete.
	if left, _ := Scan(dir); len(left) != 3 {
		t.Fatalf("plan deleted files: %v", names(left))
	}
	// Zero policy prunes nothing.
	if plan, _ := Plan(dir, Policy{}, now); len(plan) != 0 {
		t.Fatalf("zero policy plan = %v", names(plan))
	}
}

func TestPruneNeverTouchesInUse(t *testing.T) {
	dir := t.TempDir()
	held := writeEntry(t, dir, "held.msixvc", 1000, 90*24*time.Hour)
	writeEntry(t, dir, "free.msixvc", 10, 80*24*time.Hour)

	release, err := MarkInUse(held)
	if err != nil {
		t.Fatal(err)
	}
	if !IsInUse(held) {
		t.Fatal("marker not seen")
	}
	// Even Keep=0/age/bytes pressure that would remove everything spares it,
	// and its bytes do not count against MaxBytes.
	removed, err := Prune(dir, Policy{Keep: 1, MaxAge: time.Hour, MaxBytes: 1}, now)
	if err != nil {
		t.Fatal(err)
	}
	if got := names(removed); len(got) != 1 || got[0] != "free.msixvc" {
		t.Fatalf("removed = %v", got)
	}
	if _, err := os.Stat(held); err != nil {
		t.Fatal("in-use entry was pruned")
	}
	// The marker itself is not an entry.
	if left, _ := Scan(dir); len(left) != 1 || left[0].Name != "held.msixvc" || !left[0].InUse {
		t.Fatalf("scan = %+v", left)
	}

	if err := release(); err != nil {
		t.Fatal(err)
	}
	if IsInUse(held) {
		t.Fatal("marker survived release")
	}
	removed, err = Prune(dir, Policy{MaxAge: time.Hour}, now)
	if err != nil || len(removed) != 1 {
		t.Fatalf("after release removed = %v err=%v", names(removed), err)
	}
}

func TestScanMissingDirAndDirEntry(t *testing.T) {
	if entries, err := Scan(filepath.Join(t.TempDir(), "nope")); err != nil || entries != nil {
		t.Fatalf("missing dir: %v %v", entries, err)
	}
	dir := t.TempDir()
	sub := filepath.Join(dir, "pkgdir")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "inner.bin"), make([]byte, 42), 0o644); err != nil {
		t.Fatal(err)
	}
	entries, err := Scan(dir)
	if err != nil || len(entries) != 1 || entries[0].Size != 42 {
		t.Fatalf("dir entry = %+v err=%v", entries, err)
	}
}

func TestInstallOptions(t *testing.T) {
	if InstallOnly().ShouldLaunch() {
		t.Fatal("InstallOnly must not launch")
	}
	if !InstallAndLaunch().ShouldLaunch() {
		t.Fatal("InstallAndLaunch must launch")
	}
	var zero InstallOptions
	if zero.ShouldLaunch() {
		t.Fatal("zero value must be install-without-launch")
	}
}

func TestResolveLatest(t *testing.T) {
	cases := []struct {
		versions []string
		want     string
	}{
		{[]string{"1.21.50.07", "1.21.114.1", "1.21.60.20"}, "1.21.114.1"},
		{[]string{"1.26.9", "1.26.60", "1.26.51"}, "1.26.60"},
		{[]string{"v1.21.50", "1.21.49"}, "v1.21.50"},
		{[]string{"1.21.50-beta", "1.21.50"}, "1.21.50"},
		{[]string{"1.21.50-beta", "1.21.49"}, "1.21.50-beta"},
		{[]string{"junk", "", "1.20.0", "1.x.2"}, "1.20.0"},
		{[]string{"1.21", "1.21.0.1"}, "1.21.0.1"},
	}
	for _, tc := range cases {
		got, err := ResolveLatest(tc.versions)
		if err != nil || got != tc.want {
			t.Errorf("ResolveLatest(%v) = %q, %v; want %q", tc.versions, got, err, tc.want)
		}
	}
	if _, err := ResolveLatest([]string{"junk", ""}); !errors.Is(err, ErrNoVersions) {
		t.Fatalf("want ErrNoVersions, got %v", err)
	}
	if got, err := ResolveVersion("latest", []string{"1.21.50", "1.26.60"}); err != nil || got != "1.26.60" {
		t.Fatalf("latest spec = %q %v", got, err)
	}
	if got, err := ResolveVersion(" 1.21.50 ", nil); err != nil || got != "1.21.50" {
		t.Fatalf("concrete spec = %q %v", got, err)
	}
	if !IsLatestSpec(" Latest ") || !IsLatestSpec("") || IsLatestSpec("1.21.50") {
		t.Fatal("IsLatestSpec wrong")
	}
}
