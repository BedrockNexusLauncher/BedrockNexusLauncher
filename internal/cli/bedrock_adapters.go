package cli

import (
	"context"
	"errors"
	"os"
	"strings"

	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/mcservice"
)

// Bedrock Nexus adapters for LeviLauncher v1.1.0 subsystems that Bedrock
// structures differently. Keep Levi-only concepts behind these seams so the
// ported command files stay close to upstream.

// CurseForgeAPIKeyBuild can carry the CurseForge API key for release builds:
//
//	go build -ldflags "-X github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/cli.CurseForgeAPIKeyBuild=<key>"
//
// main may also assign it from its own build-time variable before calling
// Run. The runtime environment variable CURSEFORGE_API_KEY takes precedence.
// No key is ever embedded in source.
var CurseForgeAPIKeyBuild string

// curseForgeAPIKey resolves the CurseForge API key from the environment or
// the build-time variable, mirroring Bedrock's resolveCurseForgeAPIKey in
// minecraft.go (which lives in package main and cannot be imported here).
func curseForgeAPIKey() string {
	if k := strings.TrimSpace(os.Getenv("CURSEFORGE_API_KEY")); k != "" {
		return k
	}
	return strings.TrimSpace(CurseForgeAPIKeyBuild)
}

// errLoaderMigrationUnsupported is returned by the loader-migration stub:
// LeviLauncher's one-time migration to its embedded LeviLauncher.dll
// import-table loader (internal/leviloader upstream) has no Bedrock Nexus
// equivalent; Bedrock keeps its own loader mechanism, so there is nothing
// to migrate.
var errLoaderMigrationUnsupported = errors.New("loader migration is not supported in Bedrock Nexus")

// loaderNeedsMigration always reports false: Bedrock Nexus has no pending
// LeviLoader migration, so `doctor` reports the check as done and `play`
// never blocks on it.
func loaderNeedsMigration() bool { return false }

// loaderRunMigration is the stub behind `doctor --fix loader-migration`.
func loaderRunMigration(context.Context) (int, error) {
	return 0, errLoaderMigrationUnsupported
}

// saveVersionMetaPreserving adapts Levi's SaveVersionMeta signature to
// Bedrock's, which also carries EnableRenderDragon and
// EnableCtrlRReloadResources: the instance's current values are kept, so
// `instance set` never silently resets them.
func saveVersionMetaPreserving(name, gameVersion, typeStr string, isolation, console, editor bool, launchArgs, envVars string) string {
	cur := mcservice.GetVersionMeta(name)
	return mcservice.SaveVersionMeta(name, gameVersion, typeStr, isolation, console, editor,
		cur.EnableRenderDragon, cur.EnableCtrlRReloadResources, launchArgs, envVars)
}
