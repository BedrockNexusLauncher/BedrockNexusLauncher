package shaders

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/materialbin"
)

func fakeMaterial(t *testing.T, version uint64, name string) []byte {
	t.Helper()
	def := &materialbin.CompiledMaterialDefinition{
		Version: version, EncryptionVariant: materialbin.EncryptionVariantNone, Name: name,
	}
	b, err := def.MarshalBinary(version)
	if err != nil {
		t.Fatalf("marshal material v%d: %v", version, err)
	}
	if _, _, err := materialbin.ParseAuto(b); err != nil {
		t.Fatalf("fake material v%d does not parse: %v", version, err)
	}
	return b
}

func makeZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// setupInstance creates versionsRoot/Survival with a vanilla RenderChunk
// material (version 22) plus an unrelated vanilla material.
func setupInstance(t *testing.T) (*Manager, string, []byte) {
	t.Helper()
	root := t.TempDir()
	vanilla := fakeMaterial(t, 22, "RenderChunk")
	gameDir := filepath.Join(root, "Survival", "data", "renderer", "materials")
	if err := os.MkdirAll(gameDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gameDir, "RenderChunk.material.bin"), vanilla, 0644); err != nil {
		t.Fatal(err)
	}
	m := &Manager{VersionsDir: func() (string, error) { return root, nil }}
	return m, root, vanilla
}

func shaderZip(t *testing.T, version uint64) []byte {
	t.Helper()
	return makeZip(t, map[string][]byte{
		"MyShader/manifest.json":                               []byte(`{"header":{"name":"§aMy Shader"}}`),
		"MyShader/renderer/materials/RenderChunk.material.bin": fakeMaterial(t, version, "RenderChunk"),
		"MyShader/renderer/materials/Sky.material.bin":         fakeMaterial(t, version, "Sky"),
		"MyShader/textures/sky.png":                            []byte("png"),
	})
}

func TestInspectZip(t *testing.T) {
	pack, code := InspectZip(shaderZip(t, 22))
	if code != "" || pack.Name != "My Shader" || len(pack.Materials) != 2 ||
		pack.IgnoredFiles != 2 || pack.Compat != CompatUnknown {
		t.Fatalf("pack=%+v code=%s", pack, code)
	}
	for _, mat := range pack.Materials {
		if !mat.ParseOK || mat.MaterialVersion != 22 || len(mat.SHA256) != 64 {
			t.Fatalf("material=%+v", mat)
		}
	}
	if _, code := InspectZip(makeZip(t, map[string][]byte{"a.txt": []byte("x")})); code != ErrNoMaterials {
		t.Fatalf("no materials: %s", code)
	}
	if _, code := InspectZip([]byte("not a zip")); code != ErrBadZip {
		t.Fatalf("bad zip: %s", code)
	}
	// Traversal entry is refused even though only basenames would be written.
	evil := makeZip(t, map[string][]byte{
		"../renderer/materials/RenderChunk.material.bin": fakeMaterial(t, 22, "RenderChunk"),
	})
	if _, code := InspectZip(evil); code != ErrBadZip {
		t.Fatalf("traversal: %s", code)
	}
	// Same material name, different content (root vs subpack): refuse.
	dup := makeZip(t, map[string][]byte{
		"renderer/materials/RenderChunk.material.bin":            fakeMaterial(t, 22, "RenderChunk"),
		"subpacks/a/renderer/materials/RenderChunk.material.bin": fakeMaterial(t, 21, "RenderChunk"),
		"subpacks/b/renderer/materials/Sky.material.bin":         fakeMaterial(t, 22, "Sky"),
		"subpacks/b2/renderer/materials/Sky.material.bin":        fakeMaterial(t, 22, "Sky"),
	})
	if _, code := InspectZip(dup); code != ErrDuplicate {
		t.Fatalf("duplicate: %s", code)
	}
	// Unparseable material: incompatible, never ok/unknown.
	garbage := makeZip(t, map[string][]byte{
		"renderer/materials/RenderChunk.material.bin": []byte("garbage"),
	})
	pack, code = InspectZip(garbage)
	if code != "" || pack.Compat != CompatIncompatible || pack.Materials[0].ParseOK {
		t.Fatalf("garbage pack=%+v code=%s", pack, code)
	}
}

func TestImportEnableDisableRestore(t *testing.T) {
	m, root, vanilla := setupInstance(t)
	gameDir := filepath.Join(root, "Survival", "data", "renderer", "materials")

	info, code := m.Import("Survival", "", "file:MyShader.zip", shaderZip(t, 22))
	if code != "" || info.Name != "My Shader" || info.Enabled ||
		info.Compat != CompatOK || info.GameMaterialVersion != 22 {
		t.Fatalf("import info=%+v code=%s", info, code)
	}
	if code := m.SetEnabled("Survival", "My Shader", true); code != "" {
		t.Fatalf("enable: %s", code)
	}
	list, _ := m.List("Survival")
	if len(list) != 1 || !list[0].Enabled || !list[0].ActiveVerified {
		t.Fatalf("list=%+v", list)
	}
	// Shader Sky material was added; RenderChunk replaced.
	if _, err := os.Stat(filepath.Join(gameDir, "Sky.material.bin")); err != nil {
		t.Fatal("Sky material not installed")
	}
	if code := m.SetEnabled("Survival", "My Shader", false); code != "" {
		t.Fatalf("disable: %s", code)
	}
	got, err := os.ReadFile(filepath.Join(gameDir, "RenderChunk.material.bin"))
	if err != nil || !bytes.Equal(got, vanilla) {
		t.Fatal("vanilla RenderChunk not restored byte-exact")
	}
	if _, err := os.Stat(filepath.Join(gameDir, "Sky.material.bin")); !os.IsNotExist(err) {
		t.Fatal("shader-added Sky material not removed")
	}
	list, _ = m.List("Survival")
	if list[0].Enabled {
		t.Fatal("still enabled after disable")
	}
	// RestoreVanilla with nothing active is a verified no-op.
	rep, code := m.RestoreVanilla("Survival", false)
	if code != "" || !rep.Verified || rep.WasEnabled != "" {
		t.Fatalf("restore noop rep=%+v code=%s", rep, code)
	}
	// Enable again, then RestoreVanilla removes it and reports files.
	if code := m.SetEnabled("Survival", "My Shader", true); code != "" {
		t.Fatalf("re-enable: %s", code)
	}
	rep, code = m.RestoreVanilla("Survival", false)
	if code != "" || !rep.Verified || rep.WasEnabled != "My Shader" ||
		len(rep.Restored) != 1 || len(rep.Removed) != 1 {
		t.Fatalf("restore rep=%+v code=%s", rep, code)
	}
	got, _ = os.ReadFile(filepath.Join(gameDir, "RenderChunk.material.bin"))
	if !bytes.Equal(got, vanilla) {
		t.Fatal("vanilla not restored by RestoreVanilla")
	}
	if code := m.Uninstall("Survival", "My Shader"); code != "" {
		t.Fatalf("uninstall: %s", code)
	}
	if list, _ := m.List("Survival"); len(list) != 0 {
		t.Fatalf("list after uninstall=%+v", list)
	}
	if code := m.Uninstall("Survival", "My Shader"); code != ErrNotInstalled {
		t.Fatalf("second uninstall: %s", code)
	}
}

func TestCompatVersions(t *testing.T) {
	m, _, _ := setupInstance(t)
	// Material version 21 vs game 22: incompatible (needs update).
	info, code := m.Import("Survival", "Old", "", shaderZip(t, 21))
	if code != "" || info.Compat != CompatIncompatible {
		t.Fatalf("old shader info=%+v code=%s", info, code)
	}
	// Instance without game materials: compat unknown, enable refused.
	root2 := t.TempDir()
	m2 := &Manager{VersionsDir: func() (string, error) { return root2, nil }}
	info, code = m2.Import("Fresh", "S", "", shaderZip(t, 22))
	if code != "" || info.Compat != CompatUnknown || info.GameMaterialVersion != 0 {
		t.Fatalf("fresh info=%+v code=%s", info, code)
	}
	if code := m2.SetEnabled("Fresh", "S", true); code != ErrNoGameDir {
		t.Fatalf("enable without game dir: %s", code)
	}
}

func TestSwitchingShadersAndModifiedGuard(t *testing.T) {
	m, root, vanilla := setupInstance(t)
	gameDir := filepath.Join(root, "Survival", "data", "renderer", "materials")
	other := makeZip(t, map[string][]byte{
		"renderer/materials/RenderChunk.material.bin": fakeMaterial(t, 22, "RenderChunkOther"),
	})
	if _, code := m.Import("Survival", "A", "", shaderZip(t, 22)); code != "" {
		t.Fatal(code)
	}
	if _, code := m.Import("Survival", "B", "", other); code != "" {
		t.Fatal(code)
	}
	if code := m.SetEnabled("Survival", "A", true); code != "" {
		t.Fatal(code)
	}
	// Enabling B restores A first; vanilla backup must still be the original.
	if code := m.SetEnabled("Survival", "B", true); code != "" {
		t.Fatalf("switch to B: %s", code)
	}
	list, _ := m.List("Survival")
	for _, s := range list {
		if s.Name == "A" && s.Enabled {
			t.Fatal("A still enabled after switch")
		}
		if s.Name == "B" && (!s.Enabled || !s.ActiveVerified) {
			t.Fatalf("B not active: %+v", s)
		}
	}
	if _, err := os.Stat(filepath.Join(gameDir, "Sky.material.bin")); !os.IsNotExist(err) {
		t.Fatal("A's Sky material left behind after switch")
	}
	// Game update changes RenderChunk while B active: disable refuses.
	updated := fakeMaterial(t, 23, "RenderChunk")
	if err := os.WriteFile(filepath.Join(gameDir, "RenderChunk.material.bin"), updated, 0644); err != nil {
		t.Fatal(err)
	}
	if code := m.SetEnabled("Survival", "B", false); code != ErrModified {
		t.Fatalf("disable over modified game file: %s", code)
	}
	got, _ := os.ReadFile(filepath.Join(gameDir, "RenderChunk.material.bin"))
	if !bytes.Equal(got, updated) {
		t.Fatal("modified game file was overwritten despite refusal")
	}
	// Explicit force restore puts the backed-up vanilla back.
	rep, code := m.RestoreVanilla("Survival", true)
	if code != "" || !rep.Verified {
		t.Fatalf("force restore rep=%+v code=%s", rep, code)
	}
	got, _ = os.ReadFile(filepath.Join(gameDir, "RenderChunk.material.bin"))
	if !bytes.Equal(got, vanilla) {
		t.Fatal("force restore did not restore vanilla")
	}
}

func TestBackupMissingRefuses(t *testing.T) {
	m, root, _ := setupInstance(t)
	if _, code := m.Import("Survival", "A", "", shaderZip(t, 22)); code != "" {
		t.Fatal(code)
	}
	if code := m.SetEnabled("Survival", "A", true); code != "" {
		t.Fatal(code)
	}
	backup := filepath.Join(root, "Survival", "shaders", backupDirName)
	if err := os.RemoveAll(backup); err != nil {
		t.Fatal(err)
	}
	if code := m.SetEnabled("Survival", "A", false); code != ErrBackupMissing {
		t.Fatalf("disable without backup: %s", code)
	}
	// Shader files untouched.
	if _, err := os.Stat(filepath.Join(root, "Survival", "data", "renderer",
		"materials", "Sky.material.bin")); err != nil {
		t.Fatal("shader file deleted despite missing backup")
	}
	if !strings.Contains(ErrBackupMissing, "ERR_") {
		t.Fatal("error code style")
	}
}

func TestInvalidNames(t *testing.T) {
	m, _, _ := setupInstance(t)
	if _, code := m.Import("../evil", "A", "", shaderZip(t, 22)); code != ErrInvalidName {
		t.Fatalf("instance traversal: %s", code)
	}
	if _, code := m.Import("Survival", "../evil", "", shaderZip(t, 22)); code != ErrInvalidName {
		t.Fatalf("shader traversal: %s", code)
	}
	if code := m.SetEnabled("Survival", "Nope", true); code != ErrNotInstalled {
		t.Fatalf("enable missing: %s", code)
	}
}
