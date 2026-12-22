package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/fsx"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/httpx"
)

// The levimc.org mod catalogue, API version 5 (verified live 2026-12-22:
// GET https://levimc.org/api/v5/mods/index.json -> 200, ETag present,
// 267 mods). Version 4 stays the install path (internal/lipindex); v5 adds
// what v4 lacks for browsing: kinds, tags usable as categories, the
// games.client compatibility list, and downloads/stars for a heat ranking.
// The live index has no explicit "heat" field, so Heat derives one.

// ModCatalogV5BaseURL is the v5 catalogue root; its index is index.json
// under it and a package detail is <id>/index.json under it.
const ModCatalogV5BaseURL = "https://levimc.org/api/v5/mods/"

// ErrModCatalogUnavailable reports that the v5 catalogue could not be
// fetched and no cached copy exists.
var ErrModCatalogUnavailable = errors.New("ERR_MOD_CATALOG_UNAVAILABLE: the mod catalogue (v5) is unreachable")

// ModIndexV5 is the v5 index document.
type ModIndexV5 struct {
	URL   string `json:"url"`
	Stats struct {
		Projects int `json:"projects"`
		Authors  int `json:"authors"`
		Versions int `json:"versions"`
	} `json:"stats"`
	Sort string       `json:"sort"`
	Mods []ModEntryV5 `json:"mods"`
}

// ModEntryV5 is one package in the v5 index.
type ModEntryV5 struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	Owner        string   `json:"owner"`
	Logo         string   `json:"logo"`
	License      string   `json:"license,omitempty"`
	Tags         []string `json:"tags"`
	Side         []string `json:"side"`
	Platform     []string `json:"platform"`
	GameVersions []string `json:"gameVersions"`
	// Games maps a side ("client", "server") to the game versions the
	// package declares support for on that side. It is empty for packages
	// that declare none.
	Games      map[string][]string `json:"games"`
	Deps       map[string]string   `json:"deps"`
	Kinds      []string            `json:"kinds"`
	Stars      int                 `json:"stars"`
	Downloads  int                 `json:"downloads,omitempty"`
	Updated    time.Time           `json:"updated"`
	Created    time.Time           `json:"created"`
	URL        string              `json:"url"`
	JSON       string              `json:"json"`
	RequiredBy int                 `json:"requiredBy"`
}

// ModDetailV5 is the subset of a v5 package detail the launcher needs
// beyond the index entry.
type ModDetailV5 struct {
	ID     string              `json:"id"`
	Name   string              `json:"name"`
	Kinds  []string            `json:"kinds"`
	Tags   []string            `json:"tags"`
	Games  map[string][]string `json:"games"`
	Latest struct {
		Variant   string            `json:"variant"`
		Version   string            `json:"version"`
		Install   string            `json:"install"`
		Deeplinks map[string]string `json:"deeplinks"`
	} `json:"latest"`
}

// HasKind reports whether the entry declares kind (case-insensitive),
// e.g. "mod".
func (m ModEntryV5) HasKind(kind string) bool {
	return containsFold(m.Kinds, kind)
}

// Categories returns the entry's browsing categories: its tags without the
// machine prefixes the catalogue mixes in ("platform:levilamina",
// "type:mod"), lower-cased and de-duplicated, in tag order.
func (m ModEntryV5) Categories() []string {
	seen := map[string]bool{}
	out := []string{}
	for _, t := range m.Tags {
		t = strings.ToLower(strings.TrimSpace(t))
		if t == "" || strings.Contains(t, ":") || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	return out
}

// HasCategory reports whether category is one of Categories().
func (m ModEntryV5) HasCategory(category string) bool {
	return containsFold(m.Categories(), category)
}

// CompatibleWithClient reports whether the entry declares support for the
// given game version on the client side (games.client). A declared version
// matches exactly, or as a dotted prefix ("1.21" covers "1.21.50.07").
// Entries declaring no client versions are not compatible: the catalogue
// simply does not vouch for them, which is exactly the dead end the filter
// exists to avoid.
func (m ModEntryV5) CompatibleWithClient(gameVersion string) bool {
	return gameVersionMatches(m.Games["client"], gameVersion)
}

// CompatibleWithSide is CompatibleWithClient for any side ("server", …).
func (m ModEntryV5) CompatibleWithSide(side, gameVersion string) bool {
	return gameVersionMatches(m.Games[strings.ToLower(strings.TrimSpace(side))], gameVersion)
}

func gameVersionMatches(declared []string, gameVersion string) bool {
	want := strings.TrimSpace(gameVersion)
	if want == "" {
		return false
	}
	for _, d := range declared {
		d = strings.TrimSpace(d)
		if d == want || strings.HasPrefix(want, d+".") {
			return true
		}
	}
	return false
}

func containsFold(list []string, want string) bool {
	want = strings.TrimSpace(want)
	for _, s := range list {
		if strings.EqualFold(strings.TrimSpace(s), want) {
			return true
		}
	}
	return false
}

// Heat is the entry's popularity score at now. The v5 index carries no
// heat field, so it is derived: log-scaled downloads dominate, stars add a
// smaller term, and both decay with the age of the last update (half-life
// ~180 days), so a recently updated package outranks an equally downloaded
// abandoned one. The score is only meaningful relative to other entries
// scored at the same now.
func (m ModEntryV5) Heat(now time.Time) float64 {
	base := math.Log1p(float64(max(m.Downloads, 0)))*10 + math.Log1p(float64(max(m.Stars, 0)))*5
	if m.Updated.IsZero() {
		return base * 0.5
	}
	ageDays := now.Sub(m.Updated).Hours() / 24
	if ageDays < 0 {
		ageDays = 0
	}
	return base * math.Pow(0.5, ageDays/180)
}

// SortByHeat orders mods hottest first at now, ties broken by id so the
// order is stable across fetches. It sorts in place and returns mods.
func SortByHeat(mods []ModEntryV5, now time.Time) []ModEntryV5 {
	sort.SliceStable(mods, func(i, j int) bool {
		hi, hj := mods[i].Heat(now), mods[j].Heat(now)
		if hi != hj {
			return hi > hj
		}
		return mods[i].ID < mods[j].ID
	})
	return mods
}

// ModFilterV5 narrows a v5 index. Empty fields match everything.
type ModFilterV5 struct {
	Kind     string // e.g. "mod"
	Category string // one of ModEntryV5.Categories()
	Side     string // e.g. "client"
	Platform string // e.g. "win-x64"
	// ClientGameVersion, when set, keeps only entries whose games.client
	// declares that game version.
	ClientGameVersion string
	// Query matches id, name, owner and description, case-insensitive.
	Query string
}

// FilterModsV5 returns the entries matching f, in index order.
func FilterModsV5(mods []ModEntryV5, f ModFilterV5) []ModEntryV5 {
	q := strings.ToLower(strings.TrimSpace(f.Query))
	out := []ModEntryV5{}
	for _, m := range mods {
		switch {
		case f.Kind != "" && !m.HasKind(f.Kind):
		case f.Category != "" && !m.HasCategory(f.Category):
		case f.Side != "" && !containsFold(m.Side, f.Side):
		case f.Platform != "" && !containsFold(m.Platform, f.Platform):
		case f.ClientGameVersion != "" && !m.CompatibleWithClient(f.ClientGameVersion):
		case q != "" && !strings.Contains(strings.ToLower(
			m.ID+" "+m.Name+" "+m.Owner+" "+m.Description), q):
		default:
			out = append(out, m)
		}
	}
	return out
}

// ModCatalogV5Client fetches the v5 catalogue with HTTP cache revalidation:
// a cached index (CachePath, when set) is revalidated with If-None-Match /
// If-Modified-Since, a 304 reuses it, and a failed fetch falls back to it
// marked stale instead of failing the browse page.
type ModCatalogV5Client struct {
	BaseURL   string // empty means ModCatalogV5BaseURL
	HTTP      *http.Client
	CachePath string // empty disables the disk cache
	Now       func() time.Time
}

// NewModCatalogV5Client returns a client for the public catalogue using the
// launcher's HTTP settings, caching at cachePath (may be empty).
func NewModCatalogV5Client(cachePath string) *ModCatalogV5Client {
	return &ModCatalogV5Client{
		BaseURL:   ModCatalogV5BaseURL,
		HTTP:      httpx.NewClient(20 * time.Second),
		CachePath: cachePath,
	}
}

func (c *ModCatalogV5Client) base() string {
	if strings.TrimSpace(c.BaseURL) == "" {
		return ModCatalogV5BaseURL
	}
	return strings.TrimRight(c.BaseURL, "/") + "/"
}

func (c *ModCatalogV5Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// ModIndexResult is a fetched (or revalidated, or stale-cached) v5 index.
type ModIndexResult struct {
	Index       *ModIndexV5
	ETag        string
	FetchedAt   time.Time
	FromCache   bool // served from the disk cache (304 or fetch failure)
	NotModified bool // the server confirmed the cached copy is current
	Stale       bool // fetch failed; this is the last good copy
}

type modIndexCache struct {
	ETag         string    `json:"etag"`
	LastModified string    `json:"lastModified"`
	FetchedAt    time.Time `json:"fetchedAt"`
	Body         []byte    `json:"body"`
}

func (c *ModCatalogV5Client) loadCache() *modIndexCache {
	if c.CachePath == "" {
		return nil
	}
	b, err := os.ReadFile(c.CachePath)
	if err != nil {
		return nil
	}
	var doc modIndexCache
	if json.Unmarshal(b, &doc) != nil || len(doc.Body) == 0 {
		return nil
	}
	return &doc
}

func (c *ModCatalogV5Client) saveCache(doc *modIndexCache) {
	if c.CachePath == "" {
		return
	}
	b, err := json.Marshal(doc)
	if err != nil {
		return
	}
	if os.MkdirAll(filepath.Dir(c.CachePath), 0o755) == nil {
		_ = fsx.WriteFileAtomic(c.CachePath, b, 0o644)
	}
}

// FetchIndex returns the v5 index, revalidating the disk cache when one
// exists. It fails only when the fetch fails and no cache exists
// (ErrModCatalogUnavailable), or the context ends.
func (c *ModCatalogV5Client) FetchIndex(ctx context.Context) (*ModIndexResult, error) {
	cached := c.loadCache()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base()+"index.json", nil)
	if err != nil {
		return nil, err
	}
	httpx.ApplyDefaultHeaders(req)
	if cached != nil {
		if cached.ETag != "" {
			req.Header.Set("If-None-Match", cached.ETag)
		}
		if cached.LastModified != "" {
			req.Header.Set("If-Modified-Since", cached.LastModified)
		}
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		if cached != nil && ctx.Err() == nil {
			return c.cachedResult(cached, false, true)
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %v", ErrModCatalogUnavailable, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified && cached != nil {
		return c.cachedResult(cached, true, false)
	}
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, resp.Body)
		if cached != nil {
			return c.cachedResult(cached, false, true)
		}
		return nil, fmt.Errorf("%w: status %d", ErrModCatalogUnavailable, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		if cached != nil && ctx.Err() == nil {
			return c.cachedResult(cached, false, true)
		}
		return nil, fmt.Errorf("%w: %v", ErrModCatalogUnavailable, err)
	}
	var idx ModIndexV5
	if err := json.Unmarshal(body, &idx); err != nil {
		return nil, fmt.Errorf("%w: decode index: %v", ErrModCatalogUnavailable, err)
	}
	doc := &modIndexCache{
		ETag:         resp.Header.Get("ETag"),
		LastModified: resp.Header.Get("Last-Modified"),
		FetchedAt:    c.now(),
		Body:         body,
	}
	c.saveCache(doc)
	return &ModIndexResult{Index: &idx, ETag: doc.ETag, FetchedAt: doc.FetchedAt}, nil
}

func (c *ModCatalogV5Client) cachedResult(doc *modIndexCache, notModified, stale bool) (*ModIndexResult, error) {
	var idx ModIndexV5
	if err := json.Unmarshal(doc.Body, &idx); err != nil {
		return nil, fmt.Errorf("%w: decode cached index: %v", ErrModCatalogUnavailable, err)
	}
	return &ModIndexResult{
		Index: &idx, ETag: doc.ETag, FetchedAt: doc.FetchedAt,
		FromCache: true, NotModified: notModified, Stale: stale,
	}, nil
}

// FetchDetail fetches one package's v5 detail document by catalogue id
// ("github.com/Owner/Name"). No caching: details change with releases and
// are fetched on demand.
func (c *ModCatalogV5Client) FetchDetail(ctx context.Context, id string) (*ModDetailV5, error) {
	id = strings.Trim(strings.TrimSpace(id), "/")
	if id == "" {
		return nil, fmt.Errorf("%w: empty package id", ErrModCatalogUnavailable)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base()+id+"/index.json", nil)
	if err != nil {
		return nil, err
	}
	httpx.ApplyDefaultHeaders(req)
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %v", ErrModCatalogUnavailable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil, fmt.Errorf("%w: status %d", ErrModCatalogUnavailable, resp.StatusCode)
	}
	var d ModDetailV5
	if err := json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&d); err != nil {
		return nil, fmt.Errorf("%w: decode detail: %v", ErrModCatalogUnavailable, err)
	}
	return &d, nil
}
