package clients

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var dllBytes = []byte("fake-latite-dll")

func digest(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func releaseJSON(digestVal, url string) string {
	return fmt.Sprintf(`{"tag_name":"v2.9.1","name":"v2.9.1: 26.44 Version Support",
"body":"Support **26.44**","html_url":"https://github.com/LatiteClient/Latite/releases/tag/v2.9.1",
"assets":[{"name":"Latite.dll","digest":%q,"browser_download_url":%q}]}`, digestVal, url)
}

func TestParseRelease(t *testing.T) {
	rel, err := ParseRelease([]byte(releaseJSON("sha256:"+digest(dllBytes),
		"https://github.com/LatiteClient/Latite/releases/download/v2.9.1/Latite.dll")))
	if err != nil || rel.Version != "v2.9.1" || rel.SupportedGame != "26.44" || rel.SHA256 != digest(dllBytes) {
		t.Fatalf("rel=%+v err=%v", rel, err)
	}
	if _, err := ParseRelease([]byte(releaseJSON("", "https://github.com/x/Latite.dll"))); err == nil ||
		!strings.Contains(err.Error(), ErrNoDigest) {
		t.Fatalf("missing digest must fail closed, got %v", err)
	}
	if _, err := ParseRelease([]byte(`{"tag_name":"v1","assets":[]}`)); err == nil ||
		!strings.Contains(err.Error(), ErrNoAsset) {
		t.Fatalf("missing asset: %v", err)
	}
}

func testManager(t *testing.T, digestVal string, served []byte) (*Manager, string) {
	t.Helper()
	root := t.TempDir()
	mux := http.NewServeMux()
	var srv *httptest.Server
	mux.HandleFunc("/latest", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, releaseJSON(digestVal, "https://github.com/LatiteClient/Latite/releases/download/v2.9.1/Latite.dll"))
	})
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	// Download URL must be github.com; rewrite transport to the test server.
	client := &http.Client{Transport: rewriteTransport{base: srv.URL, served: served}}
	m := &Manager{
		HTTP:        client,
		APIURL:      srv.URL + "/latest",
		VersionsDir: func() (string, error) { return root, nil },
		ImportDLL: func(instance, fileName string, data []byte, name, typ, version string, overwrite bool) string {
			dir := filepath.Join(root, instance, "mods", name)
			if err := os.MkdirAll(dir, 0755); err != nil {
				return ErrWrite
			}
			if os.WriteFile(filepath.Join(dir, fileName), data, 0644) != nil ||
				os.WriteFile(filepath.Join(dir, "manifest.json"),
					[]byte(`{"name":"`+name+`","entry":"`+fileName+`","version":"`+version+`","type":"`+typ+`"}`), 0644) != nil {
				return ErrWrite
			}
			_ = os.Remove(filepath.Join(dir, "manifest.json.close"))
			return ""
		},
	}
	return m, root
}

type rewriteTransport struct {
	base   string
	served []byte
}

func (rt rewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host == "github.com" {
		rec := httptest.NewRecorder()
		rec.WriteHeader(http.StatusOK)
		_, _ = rec.Write(rt.served)
		return rec.Result(), nil
	}
	return http.DefaultTransport.RoundTrip(req)
}

func TestInstallStatusToggleUninstall(t *testing.T) {
	m, _ := testManager(t, "sha256:"+digest(dllBytes), dllBytes)
	ctx := context.Background()
	if st := m.Status("Survival", "1.26.44.1"); st.Installed {
		t.Fatal("installed before install")
	}
	if code := m.Install(ctx, "Survival"); code != "" {
		t.Fatalf("install: %s", code)
	}
	st, code := m.CheckUpdate(ctx, "Survival", "1.26.44.1")
	if code != "" || !st.Installed || !st.Enabled || st.Version != "v2.9.1" ||
		st.UpdateAvailable || st.Compat != "ok" || st.SHA256 != digest(dllBytes) {
		t.Fatalf("status=%+v code=%s", st, code)
	}
	if code := m.SetEnabled("Survival", false); code != "" || m.Status("Survival", "").Enabled {
		t.Fatalf("disable: %s", code)
	}
	// Update while disabled must stay disabled.
	if code := m.Install(ctx, "Survival"); code != "" || m.Status("Survival", "").Enabled {
		t.Fatalf("update re-enabled client: %s", code)
	}
	if code := m.SetEnabled("Survival", true); code != "" || !m.Status("Survival", "").Enabled {
		t.Fatalf("enable: %s", code)
	}
	if code := m.Uninstall("Survival"); code != "" || m.Status("Survival", "").Installed {
		t.Fatalf("uninstall: %s", code)
	}
	if code := m.Uninstall("Survival"); code != ErrNotInstalled {
		t.Fatalf("second uninstall: %s", code)
	}
}

func TestInstallDigestMismatchKeepsPrevious(t *testing.T) {
	m, root := testManager(t, "sha256:"+digest([]byte("other")), dllBytes)
	dir := filepath.Join(root, "Survival", "mods", LatiteModFolder)
	_ = os.MkdirAll(dir, 0755)
	_ = os.WriteFile(filepath.Join(dir, "Latite.dll"), []byte("previous"), 0644)
	if code := m.Install(context.Background(), "Survival"); code != ErrDigest {
		t.Fatalf("want digest error, got %s", code)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "Latite.dll"))
	if string(b) != "previous" {
		t.Fatal("previous DLL was replaced on digest mismatch")
	}
}

func TestCompat(t *testing.T) {
	for game, want := range map[string]string{
		"1.26.44.1": "ok", "26.44": "ok", "1.26.50.1": "newer-game",
		"1.21.100.1": "older-game", "": "unknown",
	} {
		if got := compat(game, "26.44"); got != want {
			t.Errorf("compat(%q)=%s want %s", game, got, want)
		}
	}
	if compat("1.26.44.1", "") != "unknown" {
		t.Error("unknown supported must stay unknown")
	}
}
