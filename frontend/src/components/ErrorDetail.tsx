import { addToast, Button } from "@heroui/react";
import React from "react";
import { useTranslation } from "react-i18next";
import * as minecraft from "bindings/github.com/BedrockNexusLauncher/BedrockNexusLauncher/minecraft";
import { cn } from "@/utils/cn";
import { explainErrorDetail, splitErrorResult } from "@/utils/errorDetail";

type ErrorDetailProps = {
  code?: string;
  /** Raw detail after the code (may span lines). */
  detail: string;
  /** Offer the logs folder even when there is no detail. */
  alwaysShowLogs?: boolean;
  className?: string;
};

/**
 * Opens the launcher logs folder via the backend binding when present
 * (`GetLogsDir` + `OpenPathDir`, or a direct `OpenLogsFolder`). Returns
 * false when no binding exists yet so the UI can degrade gracefully.
 */
export const openLogsFolder = async (): Promise<boolean> => {
  const svc = minecraft as unknown as Record<string, unknown>;
  try {
    if (typeof svc.OpenLogsFolder === "function") {
      await (svc.OpenLogsFolder as () => Promise<unknown>)();
      return true;
    }
    if (typeof svc.GetLogsDir === "function") {
      const dir = String(
        (await (svc.GetLogsDir as () => Promise<unknown>)()) || "",
      ).trim();
      if (dir && typeof svc.OpenPathDir === "function") {
        await (svc.OpenPathDir as (path: string) => Promise<unknown>)(dir);
        return true;
      }
    }
  } catch {
    return false;
  }
  return false;
};

/**
 * Below-the-message part of an error dialog: likeliest causes in plain
 * words, the technical detail exactly as reported, a copy button and a
 * button to open the logs folder.
 */
export const ErrorDetail: React.FC<ErrorDetailProps> = ({
  code,
  detail,
  alwaysShowLogs,
  className,
}) => {
  const { t } = useTranslation();
  const text = String(detail || "").trim();
  const causes = React.useMemo(() => explainErrorDetail(text), [text]);
  if (!text && !alwaysShowLogs) return null;

  const report = [code, text].filter(Boolean).join("\n");
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(report);
      addToast({ title: t("errorDetail.copied"), color: "success" });
    } catch {
      addToast({ title: t("errorDetail.copy_failed"), color: "danger" });
    }
  };
  const openLogs = async () => {
    if (!(await openLogsFolder())) {
      addToast({
        title: t("common.open_folder_failed"),
        description: t("errorDetail.logs_unavailable"),
        color: "warning",
      });
    }
  };

  return (
    <div className={cn("flex min-w-0 flex-col gap-3 text-start text-sm", className)}>
      {causes.length > 0 && (
        <div className="flex flex-col gap-1">
          <div className="font-semibold text-foreground">
            {t("errorDetail.causes_title")}
          </div>
          <ul className="list-disc space-y-1 ps-5 text-default-600 dark:text-zinc-300">
            {causes.map((key) => (
              <li key={key}>{t(`errors.explain.${key}`)}</li>
            ))}
          </ul>
        </div>
      )}
      {text && (
        <details className="rounded-xl border border-default-200 dark:border-white/10 bg-default-50 dark:bg-white/5">
          <summary className="cursor-pointer select-none px-3 py-2 font-medium text-default-600 dark:text-zinc-300">
            {t("errorDetail.technical_title")}
          </summary>
          <pre className="custom-scrollbar max-h-56 select-text overflow-auto whitespace-pre-wrap break-words border-t border-default-200 dark:border-white/10 px-3 py-2 font-mono text-xs text-default-600 dark:text-zinc-300">
            {text}
          </pre>
        </details>
      )}
      <div className="flex flex-wrap items-center gap-2">
        {text && (
          <Button size="sm" variant="flat" radius="full" onPress={copy}>
            {t("errorDetail.copy")}
          </Button>
        )}
        <Button size="sm" variant="flat" radius="full" onPress={openLogs}>
          {t("errorDetail.open_logs")}
        </Button>
        <span className="text-xs text-default-400">
          {t("errorDetail.log_hint")}
        </span>
      </div>
    </div>
  );
};

/** Convenience: split a raw "ERR_X: detail" result and render ErrorDetail. */
export const ErrorResultDetail: React.FC<{
  result: string;
  alwaysShowLogs?: boolean;
  className?: string;
}> = ({ result, alwaysShowLogs, className }) => {
  const { code, detail } = splitErrorResult(result);
  return (
    <ErrorDetail
      code={code}
      detail={detail || (code ? "" : result)}
      alwaysShowLogs={alwaysShowLogs}
      className={className}
    />
  );
};
