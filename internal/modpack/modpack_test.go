package modpack

import (
	"archive/zip"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fixture builds a source tree + exported pack and returns paths.
func fixture(t *testing.T) (packPath, srcDir string) {
	t.Helper()
	srcDir = t.TempDir()
	writeFile(t, filepath.Join(srcDir, "mymod", "manifest.json"), `{"name":"mymod"}`)
	writeFile(t, filepath.Join(srcDir, "mymod", "lib", "x.dll"), "DLLBYTES")
	writeFile(t, filepath.Join(srcDir, "shader.zip"), "SHADER")
	writeFile(t, filepath.Join(srcDir, "lip.toml"), "[dependencies]\n")
	packPath = filepath.Join(t.TempDir(), "mypack"+Extension)
	man, err := Export(packPath, ExportRequest{
		Name: "My Pack", GameVersion: "1.21.0",
		LipTomlPath: filepath.Join(srcDir, "lip.toml"),
		Now:         time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC),
		Items: []ExportItem{
			{Kind: KindMod, Name: "mymod", Version: "1.0.0", SourcePath: filepath.Join(srcDir, "mymod")},
			{Kind: KindShader, Name: "shader", Version: "2", SourcePath: filepath.Join(srcDir, "shader.zip")},
			{Kind: KindResourcePack, Name: "remote-rp", Version: "3", SourceURL: "https://example.com/rp.zip", DeclaredSize: 1234},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(man.Items) != 3 || man.Items[0].SHA256 == "" || man.Items[0].Size == 0 {
		t.Fatalf("bad manifest: %+v", man)
	}
	return packPath, srcDir
}

func TestRoundtripPreviewImport(t *testing.T) {
	pack, _ := fixture(t)
	target := t.TempDir()

	p, err := PreviewArchive(pack, target)
	if err != nil {
		t.Fatal(err)
	}
	if !p.NexusManifest || !p.HasLipToml {
		t.Fatalf("preview flags: %+v", p)
	}
	if len(p.Groups[KindMod]) != 1 || len(p.Groups[KindShader]) != 1 || len(p.Groups[KindResourcePack]) != 1 {
		t.Fatalf("groups: %+v", p.Groups)
	}
	if p.TotalSize != p.BundledSize+1234 {
		t.Fatalf("sizes total=%d bundled=%d", p.TotalSize, p.BundledSize)
	}
	if len(p.Conflicts) != 0 || len(p.HashMismatches) != 0 {
		t.Fatalf("conflicts=%v mismatches=%v", p.Conflicts, p.HashMismatches)
	}
	// Preview wrote nothing.
	if entries, _ := os.ReadDir(target); len(entries) != 0 {
		t.Fatalf("preview wrote into target: %v", entries)
	}

	// Import without confirm refuses and writes nothing.
	if _, err := Import(pack, target, ImportOptions{}); !errors.Is(err, ErrNotConfirmed) {
		t.Fatalf("unconfirmed import err = %v", err)
	}
	if entries, _ := os.ReadDir(target); len(entries) != 0 {
		t.Fatalf("unconfirmed import wrote: %v", entries)
	}

	res, err := Import(pack, target, ImportOptions{Confirm: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Imported) != 2 || len(res.PendingRemote) != 1 || res.PendingRemote[0].Name != "remote-rp" {
		t.Fatalf("result: %+v", res)
	}
	got, err := os.ReadFile(filepath.Join(target, "mod", "mymod", "lib", "x.dll"))
	if err != nil || string(got) != "DLLBYTES" {
		t.Fatalf("bundled dir content: %q %v", got, err)
	}
	got, err = os.ReadFile(filepath.Join(target, "shader", "shader.zip"))
	if err != nil || string(got) != "SHADER" {
		t.Fatalf("bundled file content: %q %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(target, LipTomlName)); err != nil {
		t.Fatalf("lip.toml not imported: %v", err)
	}

	// Second import conflicts; overwrite resolves it.
	p2, err := PreviewArchive(pack, target)
	if err != nil {
		t.Fatal(err)
	}
	if len(p2.Conflicts) == 0 {
		t.Fatal("expected conflicts on re-import preview")
	}
	if _, err := Import(pack, target, ImportOptions{Confirm: true}); !errors.Is(err, ErrConflict) {
		t.Fatalf("conflicting import err = %v", err)
	}
	if _, err := Import(pack, target, ImportOptions{Confirm: true, Overwrite: true}); err != nil {
		t.Fatalf("overwrite import: %v", err)
	}
}

func TestTraversalRejected(t *testing.T) {
	dir := t.TempDir()
	pack := filepath.Join(dir, "evil"+Extension)
	f, err := os.Create(pack)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, _ := zw.Create("../escape.txt")
	w.Write([]byte("x"))
	w, _ = zw.Create(LipTomlName)
	w.Write([]byte("[dependencies]\n"))
	zw.Close()
	f.Close()

	target := filepath.Join(dir, "target")
	if _, err := PreviewArchive(pack, target); !errors.Is(err, ErrTraversal) {
		t.Fatalf("preview err = %v, want ErrTraversal", err)
	}
	if _, err := Import(pack, target, ImportOptions{Confirm: true}); !errors.Is(err, ErrTraversal) {
		t.Fatalf("import err = %v, want ErrTraversal", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "escape.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("traversal entry was written")
	}
}

func TestHashMismatchRefused(t *testing.T) {
	pack, _ := fixture(t)
	// Tamper: rebuild the zip with altered bundled content, same manifest.
	r, err := zip.OpenReader(pack)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	tampered := filepath.Join(t.TempDir(), "tampered"+Extension)
	out, err := os.Create(tampered)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(out)
	for _, zf := range r.File {
		data, err := readZipFile(zf)
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(zf.Name, "x.dll") {
			data = []byte("EVILBYTE") // same length, wrong hash
		}
		w, _ := zw.Create(zf.Name)
		w.Write(data)
	}
	zw.Close()
	out.Close()

	target := t.TempDir()
	p, err := PreviewArchive(tampered, target)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.HashMismatches) != 1 || p.HashMismatches[0] != "mymod" {
		t.Fatalf("mismatches: %v", p.HashMismatches)
	}
	if _, err := Import(tampered, target, ImportOptions{Confirm: true}); !errors.Is(err, ErrHashMismatch) {
		t.Fatalf("import err = %v, want ErrHashMismatch", err)
	}
	if entries, _ := os.ReadDir(target); len(entries) != 0 {
		t.Fatalf("hash-mismatched import wrote: %v", entries)
	}
}

func TestLeviPackWithoutManifest(t *testing.T) {
	dir := t.TempDir()
	pack := filepath.Join(dir, "levipack"+Extension)
	f, err := os.Create(pack)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, _ := zw.Create(LipTomlName)
	w.Write([]byte("[dependencies]\n\"github.com/x/y\" = \"1.0.0\"\n"))
	zw.Close()
	f.Close()

	target := filepath.Join(dir, "target")
	p, err := PreviewArchive(pack, target)
	if err != nil {
		t.Fatal(err)
	}
	if p.NexusManifest || !p.HasLipToml || p.Manifest.Name != "levipack" {
		t.Fatalf("levi preview: %+v", p)
	}
	res, err := Import(pack, target, ImportOptions{Confirm: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.LipTomlPath == "" {
		t.Fatal("lip.toml not imported from Levi pack")
	}
}

func TestExportValidation(t *testing.T) {
	dir := t.TempDir()
	if _, err := Export(filepath.Join(dir, "a"+Extension), ExportRequest{
		Name:  "x",
		Items: []ExportItem{{Kind: KindMod, Name: "../evil", SourceURL: "https://e.com"}},
	}); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("unsafe name err = %v", err)
	}
	if _, err := Export(filepath.Join(dir, "b"+Extension), ExportRequest{
		Name:  "x",
		Items: []ExportItem{{Kind: KindMod, Name: "nope"}},
	}); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("sourceless item err = %v", err)
	}
}
