package clients

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// genericManager extends the Latite test manager with a temp cache dir.
func genericManager(t *testing.T) (*Manager, string, string) {
	t.Helper()
	m, root := testManager(t, "sha256:"+digest(dllBytes), dllBytes)
	cache := t.TempDir()
	m.CacheDir = func() (string, error) { return cache, nil }
	return m, root, cache
}

func TestParseChannelAndCompatGate(t *testing.T) {
	for s, want := range map[string]Channel{
		"release": ChannelRelease, "Nightly": ChannelNightly,
		"custom-file": ChannelCustomFile, " custom-url ": ChannelCustomURL,
	} {
		if got, ok := ParseChannel(s); !ok || got != want {
			t.Errorf("ParseChannel(%q)=%q,%v", s, got, ok)
		}
	}
	if _, ok := ParseChannel("beta"); ok {
		t.Error("unknown channel accepted")
	}
	if CheckCompat("1.26.44.1", "26.44") != "ok" ||
		CheckCompat("1.26.50.1", "26.44") != "newer-game" ||
		CheckCompat("", "26.44") != "unknown" {
		t.Error("compat gate mismatch")
	}
}

func TestInstallCustomFileAndCache(t *testing.T) {
	m, root, _ := genericManager(t)
	src := filepath.Join(t.TempDir(), "MyClient.dll")
	custom := []byte("custom-dll-bytes")
	if err := os.WriteFile(src, custom, 0644); err != nil {
		t.Fatal(err)
	}
	res, code := m.InstallCustomDLL(context.Background(), "Survival", "1.26.44.1",
		ClientSource{Channel: ChannelCustomFile, FilePath: src, Version: "1.2",
			SupportedGame: "26.44", SHA256: digest(custom)}, false)
	if code != "" || res.Name != "MyClient" || res.Compat != "ok" ||
		!res.HashVerified || !res.Cached || res.SHA256 != digest(custom) {
		t.Fatalf("res=%+v code=%s", res, code)
	}
	installed := filepath.Join(root, "Survival", "mods", "MyClient", "MyClient.dll")
	if b, err := os.ReadFile(installed); err != nil || string(b) != string(custom) {
		t.Fatalf("installed dll: %v %q", err, b)
	}
	clients, code := m.ListCustomClients("Survival")
	if code != "" || len(clients) != 1 || clients[0].Channel != ChannelCustomFile ||
		!clients[0].Enabled {
		t.Fatalf("clients=%+v code=%s", clients, code)
	}
	cache, code := m.ListCache()
	if code != "" || len(cache) != 1 || !cache[0].HashOK || cache[0].ID != digest(custom) {
		t.Fatalf("cache=%+v code=%s", cache, code)
	}
	// Offline reinstall into another instance from cache only.
	res, code = m.InstallFromCache("Creative", "1.26.44.1", digest(custom), false)
	if code != "" || !res.HashVerified || res.Compat != "ok" {
		t.Fatalf("from cache res=%+v code=%s", res, code)
	}
	if b, err := os.ReadFile(filepath.Join(root, "Creative", "mods", "MyClient",
		"MyClient.dll")); err != nil || string(b) != string(custom) {
		t.Fatalf("cache-installed dll: %v", err)
	}
}

func TestInstallCustomURLAndGuards(t *testing.T) {
	m, _, cacheDir := genericManager(t)
	payload := []byte("nightly-dll")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer srv.Close()
	ctx := context.Background()

	// Loopback http download, no expected hash: recorded, not "verified".
	res, code := m.InstallCustomDLL(ctx, "Survival", "",
		ClientSource{Channel: ChannelNightly, Name: "Night Owl", Version: "n1",
			URL: srv.URL + "/owl.dll"}, false)
	if code != "" || res.HashVerified || res.Compat != "unknown" || !res.Cached {
		t.Fatalf("res=%+v code=%s", res, code)
	}
	// Expected-hash mismatch fails closed.
	if _, code := m.InstallCustomDLL(ctx, "Survival", "",
		ClientSource{Channel: ChannelCustomURL, URL: srv.URL + "/owl.dll",
			SHA256: digest([]byte("other"))}, false); code != ErrCustomDigest {
		t.Fatalf("digest guard: %s", code)
	}
	// Non-https remote URL refused; bad channel refused; non-dll refused.
	if _, code := m.InstallCustomDLL(ctx, "Survival", "",
		ClientSource{Channel: ChannelCustomURL, URL: "http://example.com/x.dll"},
		false); code != ErrChannel {
		t.Fatalf("http guard: %s", code)
	}
	if _, code := m.InstallCustomDLL(ctx, "Survival", "",
		ClientSource{Channel: Channel("beta"), URL: srv.URL + "/owl.dll"},
		false); code != ErrChannel {
		t.Fatalf("channel guard: %s", code)
	}
	if _, code := m.InstallCustomDLL(ctx, "Survival", "",
		ClientSource{Channel: ChannelCustomURL, URL: srv.URL + "/owl.zip"},
		false); code != ErrNotDLL {
		t.Fatalf("dll guard: %s", code)
	}
	// Latite's folder name is reserved for the real Latite flow.
	if _, code := m.InstallCustomDLL(ctx, "Survival", "",
		ClientSource{Channel: ChannelCustomURL, Name: LatiteModFolder,
			URL: srv.URL + "/owl.dll"}, false); code != ErrReservedName {
		t.Fatalf("reserved guard: %s", code)
	}
	// Compat gate: verified mismatch blocked, explicit allow passes.
	if res, code := m.InstallCustomDLL(ctx, "Survival", "1.26.50.1",
		ClientSource{Channel: ChannelCustomURL, Name: "Old", URL: srv.URL + "/owl.dll",
			SupportedGame: "26.44"}, false); code != ErrIncompatible || res.Compat != "newer-game" {
		t.Fatalf("compat gate res=%+v code=%s", res, code)
	}
	if _, code := m.InstallCustomDLL(ctx, "Survival", "1.26.50.1",
		ClientSource{Channel: ChannelCustomURL, Name: "Old", URL: srv.URL + "/owl.dll",
			SupportedGame: "26.44"}, true); code != "" {
		t.Fatalf("compat allow: %s", code)
	}
	// Corrupted cache entry: listed HashOK=false, install refused.
	id := digest(payload)
	if err := os.WriteFile(filepath.Join(cacheDir, id+".dll"), []byte("tampered"), 0644); err != nil {
		t.Fatal(err)
	}
	cache, _ := m.ListCache()
	found := false
	for _, e := range cache {
		if e.ID == id {
			found = true
			if e.HashOK {
				t.Fatal("corrupted cache entry reported HashOK")
			}
		}
	}
	if !found {
		t.Fatal("cache entry missing from listing")
	}
	if _, code := m.InstallFromCache("Survival", "", id, false); code != ErrCustomDigest {
		t.Fatalf("corrupt cache install: %s", code)
	}
	if _, code := m.InstallFromCache("Survival", "", digest([]byte("nope")), false); code != ErrCacheMiss {
		t.Fatalf("cache miss: %s", code)
	}
}

func TestDLLManifest(t *testing.T) {
	m, root, _ := genericManager(t)
	mods := filepath.Join(root, "Survival", "mods")
	for rel, data := range map[string]string{
		"Latite Client/Latite.dll": "latite",
		"Other/other.dll":          "other",
		"Other/readme.txt":         "not a dll",
	} {
		p := filepath.Join(mods, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if _, code := m.VerifyDLLManifest("Survival"); code != ErrManifestMiss {
		t.Fatalf("verify before generate: %s", code)
	}
	manifest, code := m.GenerateDLLManifest("Survival")
	if code != "" || len(manifest.Entries) != 2 {
		t.Fatalf("manifest=%+v code=%s", manifest, code)
	}
	rep, code := m.VerifyDLLManifest("Survival")
	if code != "" || !rep.OK || rep.Checked != 2 {
		t.Fatalf("clean verify rep=%+v code=%s", rep, code)
	}
	// Tamper one, delete one, add one.
	if err := os.WriteFile(filepath.Join(mods, "Other", "other.dll"), []byte("evil"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(mods, "Latite Client", "Latite.dll")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mods, "sneaky.dll"), []byte("new"), 0644); err != nil {
		t.Fatal(err)
	}
	rep, code = m.VerifyDLLManifest("Survival")
	if code != "" || rep.OK || len(rep.Mismatched) != 1 ||
		rep.Mismatched[0].Path != "Other/other.dll" ||
		len(rep.Missing) != 1 || rep.Missing[0] != "Latite Client/Latite.dll" ||
		len(rep.Added) != 1 || rep.Added[0] != "sneaky.dll" {
		t.Fatalf("dirty verify rep=%+v code=%s", rep, code)
	}
	// Traversal entry in a hand-edited manifest is invalid, never read.
	evil := `{"instance":"Survival","generatedAt":"x","entries":[` +
		`{"path":"../outside.dll","sha256":"` + digest([]byte("x")) + `","size":1}]}`
	if err := os.WriteFile(filepath.Join(mods, DLLManifestFile), []byte(evil), 0644); err != nil {
		t.Fatal(err)
	}
	rep, code = m.VerifyDLLManifest("Survival")
	if code != "" || rep.OK || len(rep.Invalid) != 1 {
		t.Fatalf("traversal manifest rep=%+v code=%s", rep, code)
	}
}
