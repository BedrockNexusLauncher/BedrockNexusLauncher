/**
 * Shareable theme export/import (Jiayi-style: CSS variables + metadata in
 * one JSON file). Pure functions only — no storage, no locale, no DOM
 * except the opt-in applyThemeVars helper.
 *
 * Wiring note: strings are the caller's job (props/i18n); this module
 * returns stable issue codes for the UI to localize.
 */

export interface ShareableTheme {
  format: "bedrock-nexus-theme";
  version: 1;
  name: string;
  author?: string;
  description?: string;
  /** CSS custom properties, e.g. { "--accent": "#e11d48" }. */
  vars: Record<string, string>;
  /** Optional background image URL (http/https or data:image/* only). */
  background?: string;
}

export type ThemeImportIssue =
  | "invalid_json"
  | "invalid_format"
  | "unsupported_version"
  | "missing_name"
  | "invalid_var_name"
  | "invalid_var_value"
  | "invalid_background"
  | "too_many_vars";

export interface ThemeImportResult {
  theme: ShareableTheme | null;
  issues: ThemeImportIssue[];
}

const MAX_VARS = 128;
const MAX_VALUE_LENGTH = 256;
const VAR_NAME = /^--[a-z0-9][a-z0-9-]*$/;
// Values are inlined into style properties; reject anything that can break
// out of a declaration or load/execute external content.
const UNSAFE_VALUE = /[;{}<>\\]|url\s*\(|expression\s*\(|javascript:/i;

export function exportTheme(theme: Omit<ShareableTheme, "format" | "version">): string {
  const full: ShareableTheme = { format: "bedrock-nexus-theme", version: 1, ...theme };
  return JSON.stringify(full, null, 2);
}

export function importTheme(json: string): ThemeImportResult {
  let raw: unknown;
  try {
    raw = JSON.parse(json);
  } catch {
    return { theme: null, issues: ["invalid_json"] };
  }
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) {
    return { theme: null, issues: ["invalid_format"] };
  }
  const obj = raw as Record<string, unknown>;
  const issues: ThemeImportIssue[] = [];
  if (obj.format !== "bedrock-nexus-theme") issues.push("invalid_format");
  if (obj.version !== 1) issues.push("unsupported_version");
  const name = typeof obj.name === "string" ? obj.name.trim() : "";
  if (!name) issues.push("missing_name");

  const vars: Record<string, string> = {};
  const rawVars =
    obj.vars && typeof obj.vars === "object" && !Array.isArray(obj.vars)
      ? (obj.vars as Record<string, unknown>)
      : {};
  const entries = Object.entries(rawVars);
  if (entries.length > MAX_VARS) issues.push("too_many_vars");
  for (const [key, value] of entries.slice(0, MAX_VARS)) {
    if (!VAR_NAME.test(key)) {
      issues.push("invalid_var_name");
      continue;
    }
    if (
      typeof value !== "string" ||
      value.length === 0 ||
      value.length > MAX_VALUE_LENGTH ||
      UNSAFE_VALUE.test(value)
    ) {
      issues.push("invalid_var_value");
      continue;
    }
    vars[key] = value.trim();
  }

  let background: string | undefined;
  if (obj.background !== undefined) {
    if (
      typeof obj.background === "string" &&
      (/^https:\/\//i.test(obj.background) ||
        /^data:image\/(png|jpeg|webp|gif);base64,/i.test(obj.background))
    ) {
      background = obj.background;
    } else {
      issues.push("invalid_background");
    }
  }

  if (issues.length > 0) return { theme: null, issues: [...new Set(issues)] };
  return {
    theme: {
      format: "bedrock-nexus-theme",
      version: 1,
      name,
      author: typeof obj.author === "string" ? obj.author : undefined,
      description: typeof obj.description === "string" ? obj.description : undefined,
      vars,
      background,
    },
    issues: [],
  };
}

/** Render vars as a CSS declaration block body (for preview/copy). */
export function themeVarsToCssText(vars: Record<string, string>): string {
  return Object.entries(vars)
    .filter(([k, v]) => VAR_NAME.test(k) && !UNSAFE_VALUE.test(v))
    .map(([k, v]) => `${k}: ${v};`)
    .join("\n");
}

/**
 * Apply vars to an element's inline style (default: <html>).
 * Returns a cleanup that removes exactly the vars that were set.
 */
export function applyThemeVars(
  vars: Record<string, string>,
  target?: { style: CSSStyleDeclaration },
): () => void {
  const el =
    target ?? (typeof document !== "undefined" ? document.documentElement : undefined);
  if (!el) return () => undefined;
  const applied: string[] = [];
  for (const [k, v] of Object.entries(vars)) {
    if (VAR_NAME.test(k) && !UNSAFE_VALUE.test(v)) {
      el.style.setProperty(k, v);
      applied.push(k);
    }
  }
  return () => applied.forEach((k) => el.style.removeProperty(k));
}
