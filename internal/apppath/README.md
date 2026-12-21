# Bedrock Nexus storage layout

Every path Bedrock Nexus writes is named in `apppath.go` (ported from
LeviLauncher v1.1.0's unified layout, adapted to Bedrock Nexus naming).
Directories are PascalCase, data files lowercase kebab-case. Getters only
compute paths; `EnsureDirs` creates the fixed directories once at startup
(after `storage.Prepare`), other directories are created by their writers.

```
%APPDATA%\BedrockNexus\
  config.json                       settings only; small, roamable
%LOCALAPPDATA%\BedrockNexus\        default data root (<BaseRoot>)
  Logs\startup.log
  Accounts\                         DPAPI-protected Microsoft account records
  WebView2\EBWebView\               WebView2 user data
  storage-migration.json            migration record (internal/storage)
  storage-migration.journal         in-progress migration journal
  storage-migration.lock            layout lock (exclusive, then shared)
<BaseRoot>\                         config.json base_root, or the local dir
  Instances\<instance>\             game instances (version.json in the root)
  Backups\Worlds\  Backups\Instances\
  Cache\Installers\  Cache\Updates\  Cache\Downloads\  Cache\Imports\
  Cache\gdk-pending-versions.json  Cache\gamertags.json
```

## Legacy layout and migration

Before this layout everything lived in `%APPDATA%\<exe name>\`
(default `bedrocknexus.exe`): `config.json`, `logs\`, `versions\`,
`installers\`, `backups\worlds\`, `updates\`, `microsoft-account\`,
`EBWebView\`, `user_gamertag_map.json`, `gdk_pending_versions.json`, with
`version.json` / `LargeLogo.ico` / `.levilauncher-xbox-auth-key-v1` inside
each instance.

`internal/storage.Prepare` runs at startup, before `config.json` is read,
and migrates any legacy directory that still holds data — one time,
journaled, and non-destructive: same-volume entries are renamed, cross-volume
entries are copied and the source is kept (retired as `<name>.migrated` /
`config.migrated.json` so it is not migrated twice). Nothing of the legacy
layout is deleted. If the migration cannot complete (game running from an
instance, custom data folder offline, …) every change is undone from the
journal and the launcher runs on the legacy layout
(`apppath.SetLegacyMode`) or, when the current layout already holds the
user's data, defers to the next start. An interrupted migration is rolled
back and retried at the next start.

Instance-internal files keep the Bedrock Nexus layout: `version.json` stays
in the instance root. A `.bedrocknexus\instance.json` (or a LeviLauncher
`.levilauncher\instance.json` in a shared folder) is read when present and
kept in step on write, but never required and never deleted.
