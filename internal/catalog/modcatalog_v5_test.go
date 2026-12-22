package catalog

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Shaped like the live https://levimc.org/api/v5/mods/index.json
// (verified 2026-12-22): kinds, tags with machine prefixes, games.client,
// downloads/stars, no heat field.
const v5IndexFixture = `{
  "url": "https://levimc.org/mods/",
  "stats": {"projects": 3, "authors": 2, "versions": 9},
  "sort": "relevance",
  "mods": [
    {"id": "github.com/LiteLDev/Arke", "name": "Arke", "description": "Shaders",
     "owner": "LiteLDev", "logo": "", "tags": ["visual", "shader", "platform:levilamina"],
     "side": ["client"], "platform": ["win-x64"], "gameVersions": ["1.26.60"],
     "games": {"client": ["1.26.60", "1.26.50"]}, "deps": {}, "kinds": ["mod"],
     "stars": 139, "downloads": 33991, "updated": "2026-12-09T15:00:19Z",
     "created": "2026-11-07T15:01:40Z", "url": "https://levimc.org/mods/github.com/LiteLDev/Arke/",
     "json": "https://levimc.org/api/v5/mods/github.com/LiteLDev/Arke/index.json", "requiredBy": 0},
    {"id": "github.com/example/OldUtil", "name": "OldUtil", "description": "Utility",
     "owner": "example", "logo": "", "tags": ["utility", "type:mod"],
     "side": ["client", "server"], "platform": ["win-x64"], "gameVersions": ["1.21"],
     "games": {"client": ["1.21"], "server": ["1.21.50"]}, "deps": {}, "kinds": ["mod"],
     "stars": 10, "downloads": 500, "updated": "2025-01-01T00:00:00Z",
     "created": "2024-01-01T00:00:00Z", "url": "", "json": "", "requiredBy": 2},
    {"id": "github.com/example/NoGames", "name": "NoGames", "description": "Mystery",
     "owner": "example", "logo": "", "tags": [],
     "side": ["server"], "platform": ["linux-x64"], "gameVersions": [],
     "games": {}, "deps": {}, "kinds": ["mod"],
     "stars": 0, "updated": "2026-12-01T00:00:00Z",
     "created": "2026-12-01T00:00:00Z", "url": "", "json": "", "requiredBy": 0}
  ]
}`

func TestModCatalogV5FilterAndHeat(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"abc123"`)
		_, _ = w.Write([]byte(v5IndexFixture))
	}))
	defer srv.Close()

	c := &ModCatalogV5Client{BaseURL: srv.URL + "/", HTTP: srv.Client()}
	res, err := c.FetchIndex(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Index.Mods) != 3 || res.ETag != `"abc123"` || res.FromCache {
		t.Fatalf("unexpected result: %+v", res)
	}
	mods := res.Index.Mods

	if got := mods[0].Categories(); len(got) != 2 || got[0] != "visual" || got[1] != "shader" {
		t.Fatalf("categories = %v", got)
	}
	if !mods[0].HasKind("MOD") || mods[0].HasKind("resourcepack") {
		t.Fatal("HasKind wrong")
	}
	// games.client: exact, dotted-prefix, and undeclared.
	if !mods[0].CompatibleWithClient("1.26.60") || mods[0].CompatibleWithClient("1.26.61") {
		t.Fatal("exact client compat wrong")
	}
	if !mods[1].CompatibleWithClient("1.21.50.07") {
		t.Fatal("prefix client compat wrong")
	}
	if mods[2].CompatibleWithClient("1.26.60") {
		t.Fatal("undeclared games must not be compatible")
	}

	got := FilterModsV5(mods, ModFilterV5{Kind: "mod", Side: "client", Platform: "win-x64", ClientGameVersion: "1.26.60"})
	if len(got) != 1 || got[0].Name != "Arke" {
		t.Fatalf("filter = %+v", got)
	}
	got = FilterModsV5(mods, ModFilterV5{Category: "utility"})
	if len(got) != 1 || got[0].Name != "OldUtil" {
		t.Fatalf("category filter = %+v", got)
	}
	got = FilterModsV5(mods, ModFilterV5{Query: "shaders"})
	if len(got) != 1 || got[0].Name != "Arke" {
		t.Fatalf("query filter = %+v", got)
	}

	now := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	sorted := SortByHeat(append([]ModEntryV5{}, mods...), now)
	if sorted[0].Name != "Arke" || sorted[2].Name != "NoGames" {
		t.Fatalf("heat order = %s, %s, %s", sorted[0].Name, sorted[1].Name, sorted[2].Name)
	}
	// Same downloads, fresher update wins.
	fresh := ModEntryV5{ID: "a", Downloads: 1000, Updated: now}
	stale := ModEntryV5{ID: "b", Downloads: 1000, Updated: now.AddDate(-1, 0, 0)}
	if fresh.Heat(now) <= stale.Heat(now) {
		t.Fatal("heat must decay with age")
	}
}

func TestModCatalogV5RevalidationAndStaleFallback(t *testing.T) {
	var sawIfNoneMatch string
	mode := "ok"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawIfNoneMatch = r.Header.Get("If-None-Match")
		switch mode {
		case "ok":
			w.Header().Set("ETag", `"v1"`)
			w.Header().Set("Last-Modified", "Tue, 22 Dec 2026 08:50:55 GMT")
			_, _ = w.Write([]byte(v5IndexFixture))
		case "notmodified":
			w.WriteHeader(http.StatusNotModified)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	cache := filepath.Join(t.TempDir(), "mod-catalog.v5.json")
	c := &ModCatalogV5Client{BaseURL: srv.URL + "/", HTTP: srv.Client(), CachePath: cache}

	res, err := c.FetchIndex(context.Background())
	if err != nil || res.FromCache || len(res.Index.Mods) != 3 {
		t.Fatalf("first fetch: %+v err=%v", res, err)
	}

	mode = "notmodified"
	res, err = c.FetchIndex(context.Background())
	if err != nil || !res.NotModified || !res.FromCache || res.Stale || len(res.Index.Mods) != 3 {
		t.Fatalf("revalidated fetch: %+v err=%v", res, err)
	}
	if sawIfNoneMatch != `"v1"` {
		t.Fatalf("If-None-Match sent = %q, want %q", sawIfNoneMatch, `"v1"`)
	}

	mode = "broken"
	res, err = c.FetchIndex(context.Background())
	if err != nil || !res.Stale || !res.FromCache || len(res.Index.Mods) != 3 {
		t.Fatalf("stale fallback: %+v err=%v", res, err)
	}

	// No cache + failure = unavailable.
	c2 := &ModCatalogV5Client{BaseURL: srv.URL + "/", HTTP: srv.Client()}
	if _, err := c2.FetchIndex(context.Background()); err == nil ||
		!strings.Contains(err.Error(), "ERR_MOD_CATALOG_UNAVAILABLE") {
		t.Fatalf("want unavailable, got %v", err)
	}
}

func TestModCatalogV5FetchDetail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/github.com/LiteLDev/Arke/index.json" {
			t.Errorf("path = %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"id":"github.com/LiteLDev/Arke","name":"Arke",
			"kinds":["mod"],"tags":["visual"],"games":{"client":["1.26.60"]},
			"latest":{"variant":"","version":"0.2.0",
			"install":"lip install github.com/LiteLDev/Arke@0.2.0",
			"deeplinks":{"client":"levimc://install/github.com/LiteLDev/Arke?version=0.2.0&side=client"}}}`))
	}))
	defer srv.Close()

	c := &ModCatalogV5Client{BaseURL: srv.URL + "/", HTTP: srv.Client()}
	d, err := c.FetchDetail(context.Background(), "github.com/LiteLDev/Arke")
	if err != nil {
		t.Fatal(err)
	}
	if d.Latest.Version != "0.2.0" || d.Games["client"][0] != "1.26.60" {
		t.Fatalf("detail = %+v", d)
	}
}
