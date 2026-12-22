import { Button } from "@heroui/react";
import React from "react";
import { cn } from "@/utils/cn";

export interface NewsRelease {
  tagName: string;
  name?: string;
  body?: string;
  htmlUrl?: string;
  publishedAt?: string;
  prerelease?: boolean;
}

export interface NewsTabStrings {
  title: string;
  loading: string;
  empty: string;
  loadFailed: string;
  retry: string;
  prerelease: string;
  openRelease: string;
}

export interface NewsTabProps {
  /** Pre-fetched releases; when omitted the component fetches GitHub. */
  releases?: NewsRelease[];
  /** Custom fetcher (tests/offline cache); overrides the GitHub fetch. */
  fetchReleases?: () => Promise<NewsRelease[]>;
  /** "owner/repo" for the default GitHub releases fetch. */
  repo?: string;
  /** Open a release page; defaults to window.open. */
  onOpenUrl?: (url: string) => void;
  /** Localized strings; English defaults until locale keys land. */
  strings?: Partial<NewsTabStrings>;
  className?: string;
}

const DEFAULT_STRINGS: NewsTabStrings = {
  title: "News",
  loading: "Loading releases…",
  empty: "No releases yet.",
  loadFailed: "Could not load releases.",
  retry: "Retry",
  prerelease: "Pre-release",
  openRelease: "Open release",
};

const DEFAULT_REPO = "BedrockNexusLauncher/BedrockNexusLauncher";

/** Default source: GitHub releases list (same repo the updater reads). */
export async function fetchGitHubReleases(
  repo: string = DEFAULT_REPO,
): Promise<NewsRelease[]> {
  const resp = await fetch(
    `https://api.github.com/repos/${repo}/releases?per_page=10`,
    { headers: { Accept: "application/vnd.github+json" }, cache: "no-store" },
  );
  if (!resp.ok) throw new Error(`GitHub releases: HTTP ${resp.status}`);
  const json = (await resp.json()) as Array<Record<string, unknown>>;
  return json.map((r) => ({
    tagName: String(r.tag_name || ""),
    name: typeof r.name === "string" ? r.name : undefined,
    body: typeof r.body === "string" ? r.body : undefined,
    htmlUrl: typeof r.html_url === "string" ? r.html_url : undefined,
    publishedAt:
      typeof r.published_at === "string" ? r.published_at : undefined,
    prerelease: r.prerelease === true,
  }));
}

/**
 * News / patch-notes tab (Bedrock Launcher-style). Prop-driven so the page
 * that mounts it owns routing, i18n strings and any offline cache.
 * Release bodies render as plain text — never raw HTML from the network.
 */
export const NewsTab: React.FC<NewsTabProps> = ({
  releases: releasesProp,
  fetchReleases,
  repo = DEFAULT_REPO,
  onOpenUrl,
  strings,
  className,
}) => {
  const s = { ...DEFAULT_STRINGS, ...strings };
  const [releases, setReleases] = React.useState<NewsRelease[] | null>(
    releasesProp ?? null,
  );
  const [failed, setFailed] = React.useState(false);
  const [reloadTick, setReloadTick] = React.useState(0);

  React.useEffect(() => {
    if (releasesProp) {
      setReleases(releasesProp);
      setFailed(false);
      return;
    }
    let cancelled = false;
    setFailed(false);
    (fetchReleases ?? (() => fetchGitHubReleases(repo)))()
      .then((list) => {
        if (!cancelled) setReleases(list);
      })
      .catch(() => {
        if (!cancelled) setFailed(true);
      });
    return () => {
      cancelled = true;
    };
  }, [releasesProp, fetchReleases, repo, reloadTick]);

  const open = (url: string) => {
    if (onOpenUrl) onOpenUrl(url);
    else window.open(url, "_blank", "noopener,noreferrer");
  };

  return (
    <section className={cn("flex min-w-0 flex-col gap-3 text-start", className)}>
      <h2 className="text-lg font-semibold text-foreground">{s.title}</h2>
      {failed ? (
        <div role="alert" className="flex items-center gap-3 text-sm text-danger-600 dark:text-danger-400">
          <span>{s.loadFailed}</span>
          <Button
            size="sm"
            variant="flat"
            radius="full"
            onPress={() => setReloadTick((n) => n + 1)}
          >
            {s.retry}
          </Button>
        </div>
      ) : releases === null ? (
        <div className="text-sm text-default-500">{s.loading}</div>
      ) : releases.length === 0 ? (
        <div className="text-sm text-default-500">{s.empty}</div>
      ) : (
        releases.map((r) => (
          <article
            key={r.tagName}
            className="rounded-2xl border border-default-200 bg-default-50 px-4 py-3 dark:border-white/10 dark:bg-white/5"
          >
            <div className="flex flex-wrap items-center gap-2">
              <span className="font-semibold text-foreground">
                {r.name || r.tagName}
              </span>
              {r.prerelease && (
                <span className="rounded-full bg-warning-500/15 px-2 py-0.5 text-xs font-medium text-warning-700 dark:text-warning-400">
                  {s.prerelease}
                </span>
              )}
              {r.publishedAt && (
                <time className="text-xs text-default-400" dateTime={r.publishedAt}>
                  {new Date(r.publishedAt).toLocaleDateString()}
                </time>
              )}
            </div>
            {r.body && (
              <p className="mt-2 line-clamp-6 whitespace-pre-wrap break-words text-sm text-default-600 dark:text-zinc-300">
                {r.body}
              </p>
            )}
            {r.htmlUrl && (
              <div className="mt-2">
                <Button
                  size="sm"
                  variant="flat"
                  radius="full"
                  onPress={() => open(r.htmlUrl as string)}
                >
                  {s.openRelease}
                </Button>
              </div>
            )}
          </article>
        ))
      )}
    </section>
  );
};
