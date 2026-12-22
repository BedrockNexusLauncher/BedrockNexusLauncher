import { Button } from "@heroui/react";
import React from "react";
import { cn } from "@/utils/cn";

export interface ErrorToastStrings {
  openLogs: string;
  dismiss: string;
}

export interface ErrorToastProps {
  title: string;
  message?: string;
  /** Technical detail, shown verbatim in a collapsible block. */
  detail?: string;
  /** When provided, an "open logs" button is shown (Jiayi-style toast). */
  onOpenLogs?: () => void;
  onDismiss?: () => void;
  /** Localized strings; English defaults until locale keys land. */
  strings?: Partial<ErrorToastStrings>;
  className?: string;
}

const DEFAULT_STRINGS: ErrorToastStrings = {
  openLogs: "Open logs",
  dismiss: "Dismiss",
};

/**
 * Error toast card with an open-logs action. Presentational and
 * prop-driven: the caller owns stacking/positioning and the logs binding
 * (see ErrorDetail.openLogsFolder for the existing backend route).
 */
export const ErrorToast: React.FC<ErrorToastProps> = ({
  title,
  message,
  detail,
  onOpenLogs,
  onDismiss,
  strings,
  className,
}) => {
  const s = { ...DEFAULT_STRINGS, ...strings };
  return (
    <div
      role="alert"
      className={cn(
        "flex min-w-0 flex-col gap-2 rounded-2xl border border-danger-500/30 bg-danger-500/10 px-4 py-3 text-start backdrop-blur",
        className,
      )}
    >
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0">
          <div className="font-semibold text-danger-700 dark:text-danger-400">
            {title}
          </div>
          {message && (
            <div className="text-sm text-default-600 dark:text-zinc-300">
              {message}
            </div>
          )}
        </div>
        {onDismiss && (
          <Button
            size="sm"
            variant="light"
            radius="full"
            aria-label={s.dismiss}
            onPress={onDismiss}
          >
            {s.dismiss}
          </Button>
        )}
      </div>
      {detail && (
        <pre className="custom-scrollbar max-h-32 select-text overflow-auto whitespace-pre-wrap break-words rounded-xl bg-default-50 px-3 py-2 font-mono text-xs text-default-600 dark:bg-white/5 dark:text-zinc-300">
          {detail}
        </pre>
      )}
      {onOpenLogs && (
        <div>
          <Button size="sm" variant="flat" radius="full" onPress={onOpenLogs}>
            {s.openLogs}
          </Button>
        </div>
      )}
    </div>
  );
};
