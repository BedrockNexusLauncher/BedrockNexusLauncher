package main

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"log"
	"net/http"
	neturl "net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/apppath"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/contentmgr"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/curseforge/client"
	cursetypes "github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/curseforge/client/types"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/diagnostics"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/downloader"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/gameinput"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/httpx"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/lang"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/launch"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/lip"
	lipclient "github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/lip/client"
	liptypes "github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/lip/client/types"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/marketplace"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/mcpedl"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/mcservice"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/packages"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/registry"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/resourcerules"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/skinpack"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/types"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/update"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/uwpdownload"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/vcruntime"
	"github.com/BedrockNexusLauncher/BedrockNexusLauncher/internal/versionlaunch"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// curseForgeAPIKeyBuild can carry the CurseForge API key for release
// builds, injected at link time and never committed to the repo:
//
//	go build -ldflags "-X main.curseForgeAPIKeyBuild=<key>"
//
// The runtime environment variable CURSEFORGE_API_KEY takes precedence.
// There is deliberately no key embedded in the source tree: the previous
// embedded key was committed to this public repository (only XOR/base64
// obfuscated) and must be considered public — rotate it.
var curseForgeAPIKeyBuild string

const (
	EventGameInputEnsureStart      = "gameinput.ensure.start"
	EventGameInputEnsureDone       = "gameinput.ensure.done"
	EventGameInputDownloadStart    = "gameinput.download.start"
	EventGameInputDownloadProgress = "gameinput.download.progress"
	EventGameInputDownloadDone     = "gameinput.download.done"
	EventGameInputDownloadError    = "gameinput.download.error"

	EventFileDownloadStatus   = "file.download.status"
	EventFileDownloadProgress = "file.download.progress"
	EventFileDownloadDone     = "file.download.done"
	EventFileDownloadError    = "file.download.error"

	EventVcRuntimeEnsureStart      = "vcruntime.ensure.start"
	EventVcRuntimeEnsureDone       = "vcruntime.ensure.done"
	EventVcRuntimeDownloadStart    = "vcruntime.download.start"
	EventVcRuntimeDownloadProgress = "vcruntime.download.progress"
	EventVcRuntimeDownloadDone     = "vcruntime.download.done"
	EventVcRuntimeDownloadError    = "vcruntime.download.error"
	EventVcRuntimeMissing          = "vcruntime.missing"
)

var isPreloader = false

type FileDownloadProgress struct {
	Downloaded int64
	Total      int64
	Dest       string
}

var marketClient = marketplace.NewClient()

var fileDownloader = downloader.NewManager(
	downloader.Events{
		Status:   EventFileDownloadStatus,
		Progress: EventFileDownloadProgress,
		Done:     EventFileDownloadDone,
		Error:    EventFileDownloadError,
		ProgressFactory: func(p downloader.DownloadProgress) any {
			return FileDownloadProgress{Downloaded: p.Downloaded, Total: p.Total, Dest: p.Dest}
		},
	},
	downloader.Options{Throttle: 250 * time.Millisecond, Resume: true, RemoveOnCancel: false},
)

type GameInputDownloadProgress struct {
	Downloaded int64
	Total      int64
}

// StartFileDownload downloads a catalogue file (mod pack, world, UWP
// package, …) into the temp downloads folder. Both arguments are
// remote, third-party-controlled data at every call site, so they are
// validated before use:
//
//   - filename must be a plain file name — the same guard the MSIXVC
//     flow already applied (internal/msixvc.StartNamedDownload) — and
//     the destination must stay inside the downloads folder, so a
//     crafted name cannot overwrite arbitrary files.
//   - url must be https with a public host (see
//     httpx.ValidatePublicHTTPSURL); redirects are policed by the
//     shared httpx client.
//   - md5sum, when the source API provides one (CurseForge does), is
//     verified by the downloader before the file is published; a
//     malformed value is ignored rather than trusted.
func (a *Minecraft) StartFileDownload(rawurl string, filename string, md5sum string) string {
	if filename == "" || filepath.Base(filename) != filename || strings.ContainsAny(filename, `<>:\"/\\|?*`) {
		log.Printf("StartFileDownload: rejected invalid filename %q", filename)
		return ""
	}
	parsed, err := neturl.Parse(strings.TrimSpace(rawurl))
	if err != nil || httpx.ValidatePublicHTTPSURL(parsed) != nil {
		log.Printf("StartFileDownload: rejected invalid download URL %q", rawurl)
		return ""
	}
	tempDir := filepath.Join(os.TempDir(), "BedrockNexus", "Downloads")
	_ = os.MkdirAll(tempDir, 0755)
	dest := filepath.Join(tempDir, filename)
	if filepath.Dir(dest) != tempDir {
		log.Printf("StartFileDownload: rejected out-of-folder filename %q", filename)
		return ""
	}
	md5sum = strings.ToLower(strings.TrimSpace(md5sum))
	if len(md5sum) != 32 {
		md5sum = ""
	} else if _, err := hex.DecodeString(md5sum); err != nil {
		md5sum = ""
	}
	return fileDownloader.Start(a.ctx, rawurl, dest, md5sum)
}

func (a *Minecraft) CancelFileDownload() {
	fileDownloader.Cancel()
}

func (a *Minecraft) GetDriveStats(root string) map[string]uint64 {
	return mcservice.GetDriveStats(root)
}

func (a *Minecraft) FetchHistoricalVersions(preferCN bool) map[string]interface{} {
	return mcservice.FetchHistoricalVersionsWithStore(preferCN)
}

func (a *Minecraft) FetchUWPVersions() ([]uwpdownload.Version, error) {
	return mcservice.FetchUWPVersions()
}

func (a *Minecraft) StartUWPDownload(version, updateID, channel string) (string, error) {
	return mcservice.StartUWPDownload(a.ctx, version, updateID, channel)
}

func (a *Minecraft) ResolveDownloadedUWP(version, channel string) string {
	return mcservice.ResolveDownloadedUWP(version, channel)
}

func (a *Minecraft) DeleteDownloadedUWP(version, channel string) string {
	return mcservice.DeleteDownloadedUWP(version, channel)
}

func (a *Minecraft) InstallExtractAppx(path, folderName, channel string) string {
	return mcservice.InstallExtractAppx(a.ctx, path, folderName, channel)
}

func (a *Minecraft) FetchLeviLaminaVersionDB() map[string][]string {
	res, err := mcservice.FetchLeviLaminaVersionDB()
	if err != nil {
		return map[string][]string{}
	}
	return res
}

func (a *Minecraft) InstallLeviLamina(mcVersion string, targetName string, llVersion string) string {
	return mcservice.InstallLeviLamina(a.ctx, mcVersion, targetName, llVersion)
}

func (a *Minecraft) UninstallLeviLamina(targetName string) string {
	return mcservice.UninstallLeviLamina(a.ctx, targetName)
}

func (a *Minecraft) InstallLIPPackage(targetName string, identifier string, version string) string {
	return mcservice.InstallLIPPackage(a.ctx, targetName, identifier, version)
}

func (a *Minecraft) UninstallLIPPackage(targetName string, identifier string) string {
	return mcservice.UninstallLIPPackage(a.ctx, targetName, identifier)
}

func (a *Minecraft) GetLIPPackageInstallState(targetName string, identifier string) types.LIPPackageInstallState {
	return mcservice.GetLIPPackageInstallState(a.ctx, targetName, identifier)
}

func (a *Minecraft) GetLIPPackageInstallStates(targetName string, identifiers []string) []types.LIPPackageInstallStateEntry {
	return mcservice.GetLIPPackageInstallStates(a.ctx, targetName, identifiers)
}

type KnownFolder struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

func (a *Minecraft) ListKnownFolders() []KnownFolder {
	var out []KnownFolder
	for _, k := range mcservice.ListKnownFolders() {
		out = append(out, KnownFolder{Name: k.Name, Path: k.Path})
	}
	return out
}

type ContentCounts struct {
	Worlds        int `json:"worlds"`
	ResourcePacks int `json:"resourcePacks"`
	BehaviorPacks int `json:"behaviorPacks"`
}

type ResourcePackMaterialCompatResult struct {
	HasMaterialBin      bool   `json:"hasMaterialBin"`
	Compatible          bool   `json:"compatible"`
	NeedsUpdate         bool   `json:"needsUpdate"`
	PackMaterialPath    string `json:"packMaterialPath"`
	PackMaterialVersion uint64 `json:"packMaterialVersion"`
	GameMaterialPath    string `json:"gameMaterialPath"`
	GameMaterialVersion uint64 `json:"gameMaterialVersion"`
	Error               string `json:"error"`
}

type ResourcePackMaterialUpdateResult struct {
	HasMaterialBin bool   `json:"hasMaterialBin"`
	TotalCount     int    `json:"totalCount"`
	UpdatedCount   int    `json:"updatedCount"`
	SkippedCount   int    `json:"skippedCount"`
	FailedCount    int    `json:"failedCount"`
	Error          string `json:"error"`
}

type ScreenshotInfo struct {
	Name        string `json:"name"`
	Path        string `json:"path"`
	Dir         string `json:"dir"`
	CaptureTime int64  `json:"captureTime"`
}

func (a *Minecraft) ListServers(versionName string, player string) []types.Server {
	servers, _ := mcservice.ListServers(versionName, player)
	return servers
}

func (a *Minecraft) AddServer(versionName string, player string, name string, address string, port string) string {
	return mcservice.AddServer(versionName, player, name, address, port)
}

func (a *Minecraft) UpdateServer(versionName string, player string, index string, name string, address string, port string) string {
	return mcservice.UpdateServer(versionName, player, index, name, address, port)
}

func (a *Minecraft) DeleteServer(versionName string, player string, index string) string {
	return mcservice.DeleteServer(versionName, player, index)
}

func (a *Minecraft) PingServer(host string) *mcservice.MotdBEInfo {
	info, _ := mcservice.MotdBE(host)
	return info
}

func (a *Minecraft) GetImageBase64(path string) string {
	p := strings.TrimSpace(path)
	if p == "" {
		return ""
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	mime := http.DetectContentType(b)
	enc := base64.StdEncoding.EncodeToString(b)
	return "data:" + mime + ";base64," + enc
}

type Minecraft struct {
	ctx            context.Context
	curseClient    client.CurseClient
	lipClient      lipService
	launcher       launchService
	contentManager contentService
}

type lipService interface {
	SearchPackages(q string, perPage int, page int, sort string, order string) (*liptypes.SearchPackagesResponse, error)
	GetPackage(identifier string) (*liptypes.GetPackageResponse, error)
}

type packLoader interface {
	LoadPacksForVersion(versionName string, resourcePacksDir string, behaviorPacksDir string, skinPacksDirs ...string) ([]packages.Pack, error)
}

type launchService interface {
	Launch(ctx context.Context, versionName string, checkRunning bool) string
}

type contentService interface {
	ListPacksForVersion(versionName string, player string) []packages.Pack
	ImportMcpack(name string, data []byte, overwrite bool) string
	ImportMcpackPath(name string, path string, overwrite bool) string
	ImportMcaddon(name string, data []byte, overwrite bool) string
	ImportMcaddonPath(name string, path string, overwrite bool) string
	ImportMcaddonWithPlayer(name string, player string, data []byte, overwrite bool) string
	ImportMcaddonPathWithPlayer(name string, player string, path string, overwrite bool) string
	ImportMcpackWithPlayer(name string, player string, fileName string, data []byte, overwrite bool) string
	ImportMcpackPathWithPlayer(name string, player string, path string, overwrite bool) string
	IsMcpackSkinPackPath(path string) bool
	IsMcpackSkinPack(data []byte) bool
	ImportMcworld(name string, player string, fileName string, data []byte, overwrite bool) string
	ImportMcworldPath(name string, player string, path string, overwrite bool) string
	TransferPackToVersion(sourceVersionName string, sourcePackPath string, targetVersionName string, overwrite bool) string
	TransferWorldToVersion(sourceVersionName string, sourcePlayer string, sourceWorldPath string, targetVersionName string, targetPlayer string) string
	GetPackInfo(dir string) types.PackInfo
	UpdateResourcePackMaterialBins(versionName string, packPath string) contentmgr.MaterialUpdateResult
	CheckResourcePackMaterialCompatibility(versionName string, packPath string) contentmgr.MaterialCompatResult
	DeletePack(name string, path string) string
	DeleteWorld(name string, path string) string
	ListScreenshots(versionName string, player string) []contentmgr.ScreenshotInfo
	DeleteScreenshot(versionName string, player string, path string) string
}

type MinecraftDeps struct {
	CurseClient    client.CurseClient
	LIPClient      lipService
	PackManager    packLoader
	Launcher       launchService
	ContentManager contentService
}

func NewMinecraft() *Minecraft {
	return NewMinecraftWithDeps(MinecraftDeps{})
}

func NewMinecraftWithDeps(deps MinecraftDeps) *Minecraft {
	curseClient := deps.CurseClient
	if curseClient == nil {
		curseClient = client.NewCurseClient(resolveCurseForgeAPIKey())
	}
	lipClient := deps.LIPClient
	if lipClient == nil {
		lipClient = lipclient.NewClient()
	}
	packManager := deps.PackManager
	if packManager == nil {
		packManager = packages.NewPackManager()
	}
	launcher := deps.Launcher
	if launcher == nil {
		launcher = versionlaunch.New(isPreloader)
	}
	contentManager := deps.ContentManager
	if contentManager == nil {
		contentManager = contentmgr.New(contentmgr.Deps{
			PackLoader:      packManager,
			GetContentRoots: mcservice.GetContentRoots,
			GetVersionGameInfo: func(name string) string {
				return mcservice.GetVersionMeta(name).GameVersion
			},
			ListDir: mcservice.ListDir,
		})
	}
	return &Minecraft{
		curseClient:    curseClient,
		lipClient:      lipClient,
		launcher:       launcher,
		contentManager: contentManager,
	}
}

func resolveCurseForgeAPIKey() string {
	if k := strings.TrimSpace(os.Getenv("CURSEFORGE_API_KEY")); k != "" {
		return k
	}
	if k := strings.TrimSpace(curseForgeAPIKeyBuild); k != "" {
		return k
	}
	log.Printf("CurseForge API key is not configured: set the CURSEFORGE_API_KEY environment variable or build with -ldflags \"-X main.curseForgeAPIKeyBuild=<key>\"")
	return ""
}

func (a *Minecraft) SearchLIPPackages(q string, perPage int, page int, sort string, order string) (*liptypes.SearchPackagesResponse, error) {
	return a.lipClient.SearchPackages(q, perPage, page, sort, order)
}

// McpedlSearchSubmissions searches the MCPEDL community catalogue
// (experimental, enabled via the experimental features settings).
func (a *Minecraft) McpedlSearchSubmissions(query string, page int) ([]mcpedl.Submission, error) {
	return mcpedl.Search(query, page)
}

func (a *Minecraft) GetLIPPackage(identifier string) (*liptypes.GetPackageResponse, error) {
	return a.lipClient.GetPackage(identifier)
}

func (a *Minecraft) GetLIPPackageReadme(projectURL string) (string, error) {
	return lip.FetchPackageReadme(projectURL)
}

// GetMarketplaceIndex ایندکس مارکت‌پلیس را از آدرس داده‌شده می‌خواند
// (خالی = آدرس پیش‌فرض جامعه) و ۵ دقیقه در حافظه کش می‌شود.
func (a *Minecraft) GetMarketplaceIndex(indexURL string) (*marketplace.Index, error) {
	return marketClient.GetIndex(indexURL)
}

func (a *Minecraft) GetMarketplaceItem(indexURL string, id string) (*marketplace.Item, error) {
	return marketClient.GetItem(indexURL, id)
}

func (a *Minecraft) InstallLip() string {
	return lip.Install()
}

func (a *Minecraft) CacheClean() string {
	if err := lip.CacheClean(a.ctx); err != nil {
		log.Printf("lip: cache clean failed: %v", err)
		return lip.ErrorCode(err)
	}
	return ""
}

func (a *Minecraft) GetLipVersion() string {
	return lip.GetVersion()
}

func (a *Minecraft) IsLipInstalled() bool {
	return lip.IsInstalled()
}

func (a *Minecraft) GetLatestLipVersion() (string, error) {
	return lip.GetLatestVersion()
}

func (a *Minecraft) GetLipStatus() map[string]interface{} {
	st := lip.CheckStatus()
	return map[string]interface{}{
		"path":           st.Path,
		"installed":      st.Installed,
		"upToDate":       st.UpToDate,
		"currentVersion": st.CurrentVersion,
		"latestVersion":  st.LatestVersion,
		"error":          st.Error,
	}
}

func (a *Minecraft) GetResourceRulesStatus() map[string]interface{} {
	st := resourcerules.CheckStatus(context.Background())
	return map[string]interface{}{
		"path":       st.Path,
		"installed":  st.Installed,
		"upToDate":   st.UpToDate,
		"localSha":   st.LocalSHA,
		"remoteSha":  st.RemoteSHA,
		"canCompare": st.CanCompare,
		"error":      st.Error,
	}
}

func (a *Minecraft) UpdateResourceRules() string {
	if err := resourcerules.EnsureLatestWithError(context.Background()); err != nil {
		return err.Error()
	}
	return ""
}

func (a *Minecraft) startupEssential() {
	a.ctx = application.Get().Context()

	exePath, _ := os.Executable()
	exeDir := filepath.Dir(exePath)
	os.Chdir(exeDir)
}

func (a *Minecraft) startupDeferred() {
	// Gaming Services is a GDK dependency; UWP-only users are not
	// prompted for it at startup.
	if mcservice.HasGDKInstance() {
		launch.EnsureGamingServicesInstalled(a.ctx)
	}
	mcservice.ReconcileRegisteredFlags()
}

func (a *Minecraft) EnsureGameInputInteractive() { go gameinput.EnsureInteractive(a.ctx) }

func (a *Minecraft) IsGameInputInstalled() bool { return gameinput.IsInstalled() }

func (a *Minecraft) EnsureVcRuntimeInteractive() { go vcruntime.EnsureInteractive(a.ctx) }

func (a *Minecraft) IsVcRuntimeInstalled() bool { return vcruntime.IsInstalled() }

func (a *Minecraft) IsGamingServicesInstalled() bool {
	if _, err := registry.GetAppxInfo("Microsoft.GamingServices"); err == nil {
		return true
	}
	return false
}

func (a *Minecraft) StartMsixvcDownload(url string, md5sum string) string {
	return mcservice.StartMsixvcDownload(a.ctx, url, md5sum)
}
func (a *Minecraft) ResumeMsixvcDownload() { mcservice.ResumeMsixvcDownload() }
func (a *Minecraft) CancelMsixvcDownload() { mcservice.CancelMsixvcDownload() }
func (a *Minecraft) CancelMsixvcDownloadTask(dest string) {
	mcservice.CancelMsixvcDownloadTask(dest)
}

func (a *Minecraft) InstallExtractMsixvc(name string, folderName string, isPreview bool) string {
	return mcservice.InstallExtractMsixvc(a.ctx, name, folderName, isPreview)
}

func (a *Minecraft) ResolveDownloadedMsixvc(version string, versionType string) string {
	return mcservice.ResolveDownloadedMsixvc(version, versionType)
}

func (a *Minecraft) DeleteDownloadedMsixvc(version string, versionType string) string {
	return mcservice.DeleteDownloadedMsixvc(version, versionType)
}

func (a *Minecraft) OpenWorldsExplorer(name string, isPreview bool) {
	mcservice.OpenWorldsExplorer(name, isPreview)
}

func (a *Minecraft) OpenPathDir(dir string) { mcservice.OpenPathDir(dir) }

// GetLogsDir returns the launcher logs folder (error-dialog "open logs").
func (a *Minecraft) GetLogsDir() string { return apppath.LogsDir() }

// OpenLogsFolder opens the launcher logs folder in Explorer.
func (a *Minecraft) OpenLogsFolder() { mcservice.OpenPathDir(apppath.LogsDir()) }

// Mirror-source + GitHub proxy settings (LeviLauncher v1.1.0 port).
func (a *Minecraft) GetMirrorEnabled() bool               { return mcservice.GetMirrorEnabled() }
func (a *Minecraft) SetMirrorEnabled(enabled bool) string { return mcservice.SetMirrorEnabled(enabled) }
func (a *Minecraft) GetLipGithubProxy() string            { return mcservice.GetLipGithubProxy() }
func (a *Minecraft) SetLipGithubProxy(proxy string) string {
	return mcservice.SetLipGithubProxy(proxy)
}
func (a *Minecraft) GetGithubProxyPresets() []string { return mcservice.GetGithubProxyPresets() }

func (a *Minecraft) CreateSkinPack(name string, skins []skinpack.SkinInput) string {
	path, err := skinpack.Create(name, skins)
	if err != nil {
		return err.Error()
	}
	return path
}

func (a *Minecraft) GetSkinPackEntries(path string) []skinpack.Entry {
	entries, err := skinpack.Entries(path)
	if err != nil {
		return []skinpack.Entry{}
	}
	return entries
}

func (a *Minecraft) UpdateSkinPack(path string, name string, skins []skinpack.SkinInput) string {
	if err := skinpack.Update(path, name, skins); err != nil {
		return err.Error()
	}
	return ""
}

func (a *Minecraft) OpenGameDataExplorer(isPreview bool) { mcservice.OpenGameDataExplorer(isPreview) }

func (a *Minecraft) ListDrives() []string { return mcservice.ListDrives() }

func (a *Minecraft) ListDir(path string) []types.FileEntry { return mcservice.ListDir(path) }

func (a *Minecraft) GetPathSize(path string) int64 { return mcservice.GetPathSize(path) }

func (a *Minecraft) GetPathModTime(path string) int64 { return mcservice.GetPathModTime(path) }

func (a *Minecraft) GetWorldLevelName(worldDir string) string {
	return mcservice.GetWorldLevelName(worldDir)
}

func (a *Minecraft) SetWorldLevelName(worldDir string, name string) string {
	return mcservice.SetWorldLevelName(worldDir, name)
}

func (a *Minecraft) GetWorldIconDataUrl(worldDir string) string {
	return mcservice.GetWorldIconDataUrl(worldDir)
}

func (a *Minecraft) BackupWorld(worldDir string) string { return mcservice.BackupWorld(worldDir) }

func (a *Minecraft) BackupWorldWithVersion(worldDir string, versionName string) string {
	return mcservice.BackupWorldWithVersion(worldDir, versionName)
}

func (a *Minecraft) ReadWorldLevelDatFields(worldDir string) map[string]any {
	return mcservice.ReadWorldLevelDatFields(worldDir)
}

func (a *Minecraft) WriteWorldLevelDatFields(worldDir string, args map[string]any) string {
	return mcservice.WriteWorldLevelDatFields(worldDir, args)
}

func (a *Minecraft) ReadWorldLevelDatFieldsAt(worldDir string, path []string) map[string]any {
	return mcservice.ReadWorldLevelDatFieldsAt(worldDir, path)
}

func (a *Minecraft) WriteWorldLevelDatFieldsAt(worldDir string, args map[string]any) string {
	return mcservice.WriteWorldLevelDatFieldsAt(worldDir, args)
}

func (a *Minecraft) WriteTempFile(name string, data []byte) string {
	tempDir := filepath.Join(os.TempDir(), "BedrockNexus", "TempImports")
	_ = os.MkdirAll(tempDir, 0755)
	outPath := filepath.Join(tempDir, name)
	if err := os.WriteFile(outPath, data, 0644); err != nil {
		return ""
	}
	return outPath
}

func (a *Minecraft) RemoveTempFile(path string) string {
	if path == "" {
		return ""
	}
	_ = os.Remove(path)
	return ""
}

func (a *Minecraft) CreateFolder(parent string, name string) string {
	return mcservice.CreateFolder(parent, name)
}

func (a *Minecraft) GetLanguageNames() []types.LanguageJson {
	return lang.GetLanguageNames()
}

func (a *Minecraft) GetAppVersion() string { return update.GetAppVersion() }

// GetDiagnosticsReport returns a sanitized Markdown diagnostics block (app
// version, OS, architecture, redacted startup-log tail) that the frontend
// embeds into a pre-filled GitHub bug report. The app never sends it anywhere
// itself; the user reviews and submits it on GitHub.
func (a *Minecraft) GetDiagnosticsReport() string {
	return diagnostics.Report()
}

func (a *Minecraft) GetIsBeta() bool { return update.IsBeta() }

func (a *Minecraft) CheckUpdate() types.CheckUpdate {
	cu := update.CheckUpdate(update.GetAppVersion())
	return cu
}

func (a *Minecraft) Update() bool {
	err := update.Update(update.GetAppVersion())
	if err != nil {
		log.Println(err)
		return false
	}
	return true
}

func (a *Minecraft) TestMirrorLatencies(urls []string, timeoutMs int) []map[string]interface{} {
	return mcservice.TestMirrorLatencies(urls, timeoutMs)
}

func (a *Minecraft) GetBaseRoot() string { return mcservice.GetBaseRoot() }

func (a *Minecraft) SetBaseRoot(root string) string { return mcservice.SetBaseRoot(root) }

func (a *Minecraft) GetDisableDiscordRPC() bool { return mcservice.GetDisableDiscordRPC() }

func (a *Minecraft) SetDisableDiscordRPC(disable bool) string {
	return mcservice.SetDisableDiscordRPC(disable)
}

func (a *Minecraft) GetEnableBetaUpdates() bool { return mcservice.GetEnableBetaUpdates() }

func (a *Minecraft) SetEnableBetaUpdates(enable bool) string {
	return mcservice.SetEnableBetaUpdates(enable)
}

func (a *Minecraft) GetPatchAutoRun() bool { return !mcservice.GetDisableAutoPatch() }

func (a *Minecraft) SetPatchAutoRun(enable bool) string {
	return mcservice.SetDisableAutoPatch(!enable)
}

func (a *Minecraft) GetPatchRegisterMode() string {
	return mcservice.GetPatchRegisterMode()
}

func (a *Minecraft) SetPatchRegisterMode(mode string) string {
	return mcservice.SetPatchRegisterMode(mode)
}

func (a *Minecraft) RunPatchScript() string {
	if err := RunPatchScriptManual(); err != nil {
		log.Printf("[patcher] manual run failed: %v", err)
		return "ERR_PATCH_RUN_FAILED"
	}
	return ""
}

// AcceptElevationConsent درخواست اجرای لانچر با دسترسی مدیر (UAC) را ارسال می‌کند.
// خروجی: "OK_RESTARTING" (درخواست ارسال شد و پروسه فعلی بسته می‌شود)،
// "ALREADY_ELEVATED" (لانچر همین حالا با دسترسی مدیر اجراست) یا "FAILED".
func (a *Minecraft) AcceptElevationConsent() string {
	elevationConsentPending.Store(false)
	if isElevated() {
		return "ALREADY_ELEVATED"
	}
	// قفل تک‌نسخه‌ای را آزاد می‌کنیم تا نسخه‌ی جدید (elevated) بتواند استارت شود
	releaseSingleInstanceGuard()
	if !relaunchElevated() {
		log.Printf("[startup] elevation request failed or was cancelled by the user")
		return "FAILED"
	}
	go func() {
		time.Sleep(800 * time.Millisecond)
		log.Printf("[startup] elevation accepted; exiting current (unelevated) instance")
		os.Exit(0)
	}()
	return "OK_RESTARTING"
}

// DeclineElevationConsent رد کردن اجرای با دسترسی مدیر را ثبت می‌کند؛ پچ خودکار در همین نشست اجرا نمی‌شود
func (a *Minecraft) DeclineElevationConsent() {
	elevationConsentPending.Store(false)
	SetPatchAutoRunDeclined()
	log.Printf("[startup] administrator privileges declined via UI; auto-patch skipped for this session")
}

func (a *Minecraft) ResetBaseRoot() string { return mcservice.ResetBaseRoot() }

func (a *Minecraft) CanWriteToDir(path string) bool { return mcservice.CanWriteToDir(path) }

func (a *Minecraft) GetSunTimes() mcservice.SunTimes {
	return mcservice.GetSunTimes()
}

func (a *Minecraft) ListMinecraftProcesses() []types.ProcessInfo {
	return mcservice.ListMinecraftProcesses()
}

func (a *Minecraft) KillProcess(pid int) string {
	err := mcservice.KillProcess(pid)
	if err != nil {
		return err.Error()
	}
	return ""
}

func (a *Minecraft) KillAllMinecraftProcesses() string {
	err := mcservice.KillAllMinecraftProcesses()
	if err != nil {
		return err.Error()
	}
	return ""
}

func (a *Minecraft) GetCurseForgeGameVersions(gameID string) ([]cursetypes.GameVersion, error) {
	resp, err := a.curseClient.GetGameVersions(a.ctx, gameID)
	if err != nil {
		return nil, err
	}
	var result []cursetypes.GameVersion
	seen := make(map[string]bool)
	for _, dt := range resp.Data {
		for _, v := range dt.Versions {
			if !seen[v.Name] {
				seen[v.Name] = true
				result = append(result, v)
			}
		}
	}
	return cursetypes.GameVersions(result).Sort(), nil
}

func (a *Minecraft) GetCurseForgeCategories(gameID string) ([]cursetypes.Categories, error) {
	resp, err := a.curseClient.GetCategories(a.ctx, gameID)
	if err != nil {
		return nil, err
	}
	return resp.Data, nil
}

func (a *Minecraft) SearchCurseForgeMods(gameID string, gameVersion string, classID int, categoryIDs []int, searchFilter string, sortField int, sortOrder int, pageSize int, index int) (*cursetypes.ModsResponse, error) {
	var opts []client.ModsQueryOption
	if gameID != "" {
		opts = append(opts, client.WithModsGameID(gameID))
	}
	if gameVersion != "" {
		opts = append(opts, client.WithModsGameVersion(gameVersion))
	}

	if classID > 0 {
		opts = append(opts, client.WithModsClassID(strconv.Itoa(classID)))
	}

	if len(categoryIDs) > 0 {
		var strIDs []string
		for _, id := range categoryIDs {
			strIDs = append(strIDs, strconv.Itoa(id))
		}
		jsonStr := "[" + strings.Join(strIDs, ",") + "]"
		opts = append(opts, client.WithModsCategoryIDs(jsonStr))
	}

	if searchFilter != "" {
		opts = append(opts, client.WithModsSeatchFilter(searchFilter))
	}
	if sortField > 0 {
		opts = append(opts, client.WithModsSortField(sortField))
	}
	if sortOrder == 1 {
		opts = append(opts, client.WithModsSortOrder("asc"))
	} else {
		opts = append(opts, client.WithModsSortOrder("desc"))
	}
	if pageSize > 0 {
		opts = append(opts, client.WithModsPageSize(int64(pageSize)))
	}
	if index > 0 {
		opts = append(opts, client.WithModsIndex(int64(index)))
	}

	return a.curseClient.GetMods(a.ctx, opts...)
}

func (a *Minecraft) GetCurseForgeModsByIDs(modIDs []int64) (*cursetypes.ModsResponse, error) {
	req := &client.GetModsByIdsListRequest{
		ModIds: modIDs,
	}

	return a.curseClient.GetModsByIDs(a.ctx, req)
}

func (a *Minecraft) GetCurseForgeModDescription(modID int64) (*cursetypes.StringResponse, error) {
	return a.curseClient.GetModDescription(a.ctx, modID)
}

func (a *Minecraft) GetCurseForgeModFiles(modID int64) (*cursetypes.GetModFilesResponse, error) {
	return a.curseClient.GetModFiles(a.ctx, modID)
}
