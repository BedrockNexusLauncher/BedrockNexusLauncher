package main

// Adopt-list integrations from other Bedrock launchers (2026-12-22 audit):
// deep links, unified import detection, shader manager, .mcmodpack
// preview/import, instance doctor, DLL hash manifest and custom clients.
// Backend logic lives in internal/* packages; these are thin Wails bindings.

import (
	"path/filepath"

	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/clients"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/deeplink"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/importer"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/instancebackup"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/mcservice"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/modpack"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/shaders"
)

func adoptInstanceDir(name string) string {
	return filepath.Join(mcservice.GetVersionsDir(), name)
}

// ParseDeepLink validates an OS-delivered bedrocknexus:// or levimc:// link
// and returns the confirmation request; nothing is downloaded or installed.
func (s *ModsService) ParseDeepLink(raw string) (deeplink.ConfirmRequest, error) {
	return deeplink.Parse(raw)
}

// ConvertPastedLink converts a pasted link (including jiayi://) into a
// confirmation request; the jiayi scheme itself is never registered.
func (s *ModsService) ConvertPastedLink(raw string) (deeplink.ConfirmRequest, error) {
	return deeplink.ConvertPasted(raw)
}

// DetectImportFile sniffs a file's real content kind for unified import.
func (s *ModsService) DetectImportFile(path string) (importer.Detection, error) {
	return importer.Detect(path)
}

func (s *ModsService) ListShaders(name string) ([]shaders.ShaderInfo, string) {
	return shaders.DefaultManager().List(name)
}

func (s *ModsService) ImportShader(name, shaderName, source string, zipData []byte) (shaders.ShaderInfo, string) {
	return shaders.DefaultManager().Import(name, shaderName, source, zipData)
}

func (s *ModsService) SetShaderEnabled(name, shaderName string, enabled bool) string {
	return shaders.DefaultManager().SetEnabled(name, shaderName, enabled)
}

func (s *ModsService) RestoreVanillaShader(name string, force bool) (shaders.RestoreReport, string) {
	return shaders.DefaultManager().RestoreVanilla(name, force)
}

func (s *ModsService) UninstallShader(name, shaderName string) string {
	return shaders.DefaultManager().Uninstall(name, shaderName)
}

// PreviewModpack dry-runs a .mcmodpack against an instance; writes nothing.
func (s *ModsService) PreviewModpack(name, archivePath string) (modpack.Preview, error) {
	return modpack.PreviewArchive(archivePath, adoptInstanceDir(name))
}

// ImportModpack imports after explicit confirmation in the UI.
func (s *ModsService) ImportModpack(name, archivePath string, overwrite bool) (modpack.ImportResult, error) {
	return modpack.Import(archivePath, adoptInstanceDir(name), modpack.ImportOptions{Confirm: true, Overwrite: overwrite})
}

func adoptDoctorConfig(name string) instancebackup.DoctorConfig {
	dir := adoptInstanceDir(name)
	return instancebackup.DoctorConfig{
		InstanceDir: dir,
		ModsDir:     filepath.Join(dir, "mods"),
	}
}

// DoctorInstance runs read-only instance checks; fixes are explicit only.
func (s *ModsService) DoctorInstance(name string) []instancebackup.Check {
	return instancebackup.Doctor(adoptDoctorConfig(name))
}

func (s *ModsService) ApplyDoctorFix(name, fixID string) error {
	return instancebackup.ApplyFix(instancebackup.FixID(fixID), adoptDoctorConfig(name))
}

func (s *ModsService) GenerateDLLManifest(name string) (clients.DLLManifest, string) {
	return clients.DefaultManager().GenerateDLLManifest(name)
}

func (s *ModsService) VerifyDLLManifest(name string) (clients.ManifestReport, string) {
	return clients.DefaultManager().VerifyDLLManifest(name)
}

func (s *ModsService) ListCustomClients(name string) ([]clients.CustomClientInfo, string) {
	return clients.DefaultManager().ListCustomClients(name)
}

func (s *ModsService) ListClientCache() ([]clients.CacheEntry, string) {
	return clients.DefaultManager().ListCache()
}
