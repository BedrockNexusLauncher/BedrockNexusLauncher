package importer

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeZip crafts a zip in a temp dir and returns its path, so Detect is
// exercised against real files exactly as the import flow will use it.
func writeZip(t *testing.T, name string, entries map[string]string) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for entryName, body := range entries {
		w, err := zw.Create(entryName)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func writeFile(t *testing.T, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

const packManifest = `{
  "format_version": 2,
  "header": {"name": "Cool Pack", "uuid": "11111111-1111-1111-1111-111111111111",
             "version": [1, 2, 3], "min_engine_version": [1, 21, 0]},
  "modules": [{"type": "resources", "uuid": "22222222-2222-2222-2222-222222222222", "version": [1, 0, 0]}]
}`

func TestDetectMCPack(t *testing.T) {
	p := writeZip(t, "cool.mcpack", map[string]string{
		"manifest.json":         packManifest,
		"textures/blocks/a.png": "png",
		"pack_icon.png":         "png",
	})
	det, err := Detect(p)
	if err != nil {
		t.Fatal(err)
	}
	if det.Kind != KindMCPack {
		t.Fatalf("kind = %s, warnings %v", det.Kind, det.Warnings)
	}
	if det.Manifest == nil || det.Manifest.Header.Name != "Cool Pack" ||
		det.Manifest.Header.Version != "1.2.3" || det.Manifest.Header.MinEngineVersion != "1.21.0" ||
		len(det.Manifest.Modules) != 1 || det.Manifest.Modules[0].Type != "resources" {
		t.Fatalf("manifest = %+v", det.Manifest)
	}
	if len(det.Entries) != 3 {
		t.Fatalf("entries = %v", det.Entries)
	}
}

func TestDetectMCAddonNestedAndMultiManifest(t *testing.T) {
	nested := writeZip(t, "bundle.mcaddon", map[string]string{
		"rp.mcpack": "not really a pack, detection only lists it",
		"bp.mcpack": "x",
	})
	if det, _ := Detect(nested); det.Kind != KindMCAddon {
		t.Fatalf("nested packs: kind = %s (%v)", det.Kind, det.Warnings)
	}

	multi := writeZip(t, "bundle.zip", map[string]string{
		"rp/manifest.json": packManifest,
		"bp/manifest.json": strings.Replace(packManifest, "resources", "data", 1),
	})
	if det, _ := Detect(multi); det.Kind != KindMCAddon {
		t.Fatalf("multi manifest: kind = %s (%v)", det.Kind, det.Warnings)
	}
}

func TestDetectMCWorldAndTemplate(t *testing.T) {
	world := writeZip(t, "world.mcworld", map[string]string{
		"level.dat":     "nbt",
		"levelname.txt": "My World",
		"db/000001.log": "x",
	})
	if det, _ := Detect(world); det.Kind != KindMCWorld {
		t.Fatalf("world: kind = %s (%v)", det.Kind, det.Warnings)
	}

	// Same contents named .mctemplate: a template.
	tmplByExt := writeZip(t, "world.mctemplate", map[string]string{"level.dat": "nbt"})
	if det, _ := Detect(tmplByExt); det.Kind != KindMCTemplate {
		t.Fatalf("template by ext: kind = %s (%v)", det.Kind, det.Warnings)
	}

	// A real world-template pack: manifest module world_template + level.dat,
	// detected from content even with a .zip name.
	tmplManifest := strings.Replace(packManifest, "resources", "world_template", 1)
	tmpl := writeZip(t, "template.zip", map[string]string{
		"manifest.json": tmplManifest,
		"level.dat":     "nbt",
	})
	det, _ := Detect(tmpl)
	if det.Kind != KindMCTemplate || det.Manifest == nil {
		t.Fatalf("template by manifest: kind = %s manifest %+v", det.Kind, det.Manifest)
	}
}

func TestDetectMCModAndShaderAndUnknown(t *testing.T) {
	mod := writeZip(t, "cool.mcmod", map[string]string{
		"manifest.json": `{"name":"Cool","entry":"cool.dll","version":"1.0.0","type":"preload-native","author":"Ann"}`,
		"cool.dll":      "MZ....",
	})
	det, _ := Detect(mod)
	if det.Kind != KindMCMod || det.DLLManifest == nil || det.DLLManifest.Entry != "cool.dll" {
		t.Fatalf("mcmod: %+v", det)
	}

	shader := writeZip(t, "shader.zip", map[string]string{
		"renderer/materials/RenderChunk.material.bin": "bin",
		"renderer/materials/Sky.material.bin":         "bin",
	})
	det, _ = Detect(shader)
	if det.Kind != KindShaderZip || !det.HasMaterials {
		t.Fatalf("shader: %+v", det)
	}

	unknown := writeZip(t, "stuff.mcpack", map[string]string{"readme.txt": "hi"})
	det, _ = Detect(unknown)
	if det.Kind != KindUnknown || len(det.Warnings) == 0 {
		t.Fatalf("unknown should warn about extension mismatch: %+v", det)
	}

	// A resource pack that also ships materials stays a pack.
	packShader := writeZip(t, "pack.mcpack", map[string]string{
		"manifest.json": packManifest,
		"renderer/materials/RenderChunk.material.bin": "bin",
	})
	det, _ = Detect(packShader)
	if det.Kind != KindMCPack || !det.HasMaterials {
		t.Fatalf("pack+materials: %+v", det)
	}
}

// fakePE builds a minimal PE image: MZ header with e_lfanew -> "PE\0\0".
func fakePE() []byte {
	data := make([]byte, 0x100)
	data[0], data[1] = 'M', 'Z'
	binary.LittleEndian.PutUint32(data[0x3c:0x40], 0x80)
	copy(data[0x80:], []byte{'P', 'E', 0, 0})
	return data
}

func TestDetectDLLAndNonPE(t *testing.T) {
	dll := writeFile(t, "cool.dll", fakePE())
	if det, _ := Detect(dll); det.Kind != KindDLL {
		t.Fatalf("dll: %+v", det)
	}
	// MZ magic alone is not a DLL.
	notPE := writeFile(t, "fake.dll", []byte("MZ this is just text, no PE header here at all......"))
	det, _ := Detect(notPE)
	if det.Kind != KindUnknown || len(det.Warnings) == 0 {
		t.Fatalf("fake dll: %+v", det)
	}
	empty := writeFile(t, "empty.mcpack", nil)
	if det, _ := Detect(empty); det.Kind != KindUnknown {
		t.Fatalf("empty: %+v", det)
	}
}

func TestDetectUnsafeEntriesWarn(t *testing.T) {
	p := writeZip(t, "evil.mcpack", map[string]string{
		"manifest.json": packManifest,
		"../escape.txt": "x",
		"/absolute.txt": "x",
	})
	det, _ := Detect(p)
	joined := strings.Join(det.Warnings, "\n")
	if !strings.Contains(joined, "unsafe entry path: ../escape.txt") ||
		!strings.Contains(joined, "unsafe entry path: /absolute.txt") {
		t.Fatalf("warnings = %v", det.Warnings)
	}
}

func TestDLLManifestForm(t *testing.T) {
	form := DefaultDLLManifest("Cool Mod.dll")
	if form.Name != "Cool Mod" || form.Entry != "Cool Mod.dll" ||
		form.Version != "0.0.0" || form.Type != ModTypePreloadNative {
		t.Fatalf("default form = %+v", form)
	}
	if err := form.Validate("Cool Mod.dll"); err != nil {
		t.Fatalf("default form should validate: %v", err)
	}

	bad := DLLManifestForm{
		Name: "a/b", Entry: "../other.exe", Version: "not-a-version", Type: "cheat",
	}
	err := bad.Validate("cool.dll")
	var ve *ValidationError
	if !errors.As(err, &ve) || !errors.Is(err, ErrInvalidDLLManifest) {
		t.Fatalf("expected ValidationError, got %v", err)
	}
	if len(ve.Fields) != 4 {
		t.Fatalf("expected 4 field errors, got %+v", ve.Fields)
	}

	// Entry must match the imported file; empty type defaults.
	mismatch := DLLManifestForm{Name: "X", Entry: "other.dll", Version: "1.2"}
	if err := mismatch.Validate("cool.dll"); err == nil {
		t.Fatal("entry mismatch should fail")
	}
	if err := mismatch.Validate(""); err != nil {
		t.Fatalf("empty type should default and validate: %v", err)
	}
	if got := mismatch.Normalized().Type; got != DefaultModType {
		t.Fatalf("normalized type = %q", got)
	}
}
