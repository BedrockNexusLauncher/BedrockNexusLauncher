package update

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/apppath"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/eventsink"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/types"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/utils"
	"github.com/mouuff/go-rocket-update/pkg/provider"
	"github.com/mouuff/go-rocket-update/pkg/updater"
)

// Headless self-update for the CLI, ported from LeviLauncher v1.1.0 but
// keeping Bedrock Nexus's hardened chain: release metadata from
// api.github.com only, the ZIP only from the release's own GitHub asset
// (validateReleaseAssetURL, direct URL, no mirrors), and installation only
// after its SHA-256 matches the checksum published with the release. A ZIP
// left over in the updates folder is reused only when it verifies against
// the freshly fetched release.

type ApplyResult struct {
	// From and To are the versions before and after, with a leading "v".
	// To is empty when no newer release was found.
	From string
	To   string
}

var errNeedsElevation = errors.New("ERR_UPDATE_ADMIN_REQUIRED: the launcher folder is not writable; run as administrator")

// CheckUpdateErr is CheckUpdate for callers that need to know why a check
// failed: a network or metadata failure is returned as an error starting
// with ERR_UPDATE_RELEASE_UNAVAILABLE instead of "no update". includeBeta
// also accepts prereleases, on top of the beta setting and beta builds.
func CheckUpdateErr(ctx context.Context, version string, includeBeta bool) (types.CheckUpdate, error) {
	cur := strings.TrimSpace(version)
	if cur == "" {
		cur = GetAppVersion()
	}
	releases, err := fetchReleases(ctx)
	if err != nil {
		return types.CheckUpdate{Version: cur}, fmt.Errorf("ERR_UPDATE_RELEASE_UNAVAILABLE: %w", err)
	}
	if release, ok := selectUpdateReleaseFor(releases, cur, includeBeta || getAcceptBeta()); ok {
		return types.CheckUpdate{IsUpdate: true, Version: release.TagName, Body: release.Body}, nil
	}
	return types.CheckUpdate{IsUpdate: false, Version: cur}, nil
}

// Apply downloads the newest release and installs it over the running
// executable. Unlike Update it never elevates, restarts or exits: when this
// process cannot write the install directory it fails with
// ERR_UPDATE_ADMIN_REQUIRED, and the new version runs from the next start.
// Status and progress events go to the context's event sink. Errors start
// with their ERR_UPDATE_* code; ERR_UPDATE_NOT_AVAILABLE means the running
// version is already the newest. An empty version means the running one.
func Apply(ctx context.Context, version string, includeBeta bool) (ApplyResult, error) {
	sink := eventsink.From(ctx)
	sink.Emit(EventAppUpdateStatus, "checking")
	exePath, err := os.Executable()
	if err != nil {
		return ApplyResult{}, emitUpdateError("ERR_UPDATE_GENERIC", fmt.Errorf("locating own executable: %w", err))
	}
	instDir := filepath.Dir(exePath)

	cur := strings.TrimSpace(version)
	if cur == "" {
		cur = GetAppVersion()
	}
	curVer := cur
	if !strings.HasPrefix(curVer, "v") {
		curVer = "v" + curVer
	}
	res := ApplyResult{From: curVer}
	releases, err := fetchReleases(ctx)
	if err != nil {
		return res, emitUpdateError("ERR_UPDATE_RELEASE_UNAVAILABLE", err)
	}
	release, ok := selectUpdateReleaseFor(releases, cur, includeBeta || getAcceptBeta())
	target := strings.TrimSpace(release.TagName)
	if !ok || target == "" {
		return res, emitUpdateError("ERR_UPDATE_NOT_AVAILABLE", fmt.Errorf("no update available"))
	}
	ver := target
	if !strings.HasPrefix(ver, "v") {
		ver = "v" + ver
	}
	res.To = ver

	if runtime.GOOS == "windows" && !utils.CanWriteDir(instDir) {
		return res, errNeedsElevation
	}

	archName := fmt.Sprintf("%s.zip", ver)
	execName := "BedrockNexus"
	if runtime.GOOS == "windows" {
		execName += ".exe"
	}

	updDir := apppath.UpdatesDir()
	if err := os.MkdirAll(updDir, 0o755); err != nil {
		return res, emitUpdateError("ERR_UPDATE_WRITE_FAILED", err)
	}
	zipPath := filepath.Join(updDir, archName)

	zipAsset := findAssetByName(release, expectedZipAssetName())
	if zipAsset == nil {
		return res, emitUpdateError("ERR_UPDATE_ASSET_MISSING", fmt.Errorf("release %s has no %s asset", target, expectedZipAssetName()))
	}
	if err := validateReleaseAssetURL(zipAsset.BrowserDownloadURL); err != nil {
		return res, emitUpdateError("ERR_UPDATE_VERIFY_FAILED", err)
	}
	expectedSHA, err := expectedUpdateSHA256(ctx, release, zipAsset)
	if err != nil {
		return res, emitUpdateError("ERR_UPDATE_VERIFY_FAILED", err)
	}

	verified := false
	if fi, statErr := os.Stat(zipPath); statErr == nil && fi.Size() > 0 {
		if err := verifyFileSHA256(zipPath, expectedSHA); err == nil {
			verified = true
			sink.Emit(EventAppUpdateStatus, "downloaded")
			sink.Emit(EventAppUpdateProgress, AppUpdateProgress{Phase: "download", Downloaded: fi.Size(), Total: fi.Size()})
		} else {
			_ = os.Remove(zipPath)
		}
	}
	if !verified {
		if err := downloadUpdateAsset(ctx, buildAssetCandidateURLs(zipAsset.BrowserDownloadURL), zipPath); err != nil {
			return res, emitUpdateError("ERR_UPDATE_DOWNLOAD_FAILED", err)
		}
		if err := verifyFileSHA256(zipPath, expectedSHA); err != nil {
			_ = os.Remove(zipPath)
			return res, emitUpdateError("ERR_UPDATE_VERIFY_FAILED", err)
		}
	}

	u := &updater.Updater{
		Provider:       &provider.Zip{Path: zipPath},
		ExecutableName: execName,
		Version:        curVer,
	}

	sink.Emit(EventAppUpdateStatus, "installing")
	status, err := u.Update()
	if err != nil {
		return res, emitUpdateError("ERR_UPDATE_INSTALL_FAILED", err)
	}

	_ = u.CleanUp()
	_ = os.RemoveAll(updDir)
	log.Printf("Update status: %+v", status)
	sink.Emit(EventAppUpdateStatus, "installed")
	return res, nil
}
