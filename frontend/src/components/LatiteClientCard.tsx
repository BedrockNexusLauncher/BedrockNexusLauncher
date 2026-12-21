import React, { useCallback, useEffect, useState } from "react";
import { Button, Card, CardBody, Chip, Spinner, Switch, addToast } from "@heroui/react";
import { useTranslation } from "react-i18next";
import { Browser } from "@wailsio/runtime";
import { FiAlertTriangle, FiDownload, FiExternalLink, FiRefreshCw, FiTrash2 } from "react-icons/fi";
import {
  CheckLatiteUpdate,
  GetLatiteStatus,
  InstallLatite,
  SetLatiteEnabled,
  UninstallLatite,
} from "bindings/github.com/BedrockNexusLauncher/BedrockNexusLauncher/modsservice";
import { LAYOUT } from "@/constants/layout";
import { cn } from "@/utils/cn";

type LatiteStatus = {
  installed: boolean;
  enabled: boolean;
  version: string;
  latestVersion: string;
  updateAvailable: boolean;
  supportedGame: string;
  gameVersion: string;
  compat: string;
  repoUrl: string;
  error: string;
};

// Latite keeps its own identity and credit; Nexus only installs/updates the
// official DLL (SHA-256 verified in the backend) into the current instance.
export const LatiteClientCard: React.FC<{ instanceName: string }> = ({ instanceName }) => {
  const { t } = useTranslation();
  const [status, setStatus] = useState<LatiteStatus | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const errText = useCallback(
    (code: string) => t(`mods.latite_err_${code.replace("ERR_", "").toLowerCase()}`, {
      defaultValue: t("mods.latite_err_generic"),
    }) as string,
    [t],
  );

  const refresh = useCallback(async (checkUpdate: boolean) => {
    if (!instanceName) return;
    try {
      const st = (checkUpdate
        ? await CheckLatiteUpdate(instanceName)
        : await GetLatiteStatus(instanceName)) as unknown as LatiteStatus;
      setStatus(st);
      setError(st?.error ? errText(st.error) : "");
    } catch {
      setError(errText("ERR_LATITE_NETWORK"));
    }
  }, [instanceName, errText]);

  useEffect(() => {
    setStatus(null);
    void refresh(true);
  }, [refresh]);

  const act = async (fn: () => Promise<string>, okKey: string) => {
    setBusy(true);
    setError("");
    try {
      const code = await fn();
      if (code) {
        setError(errText(code));
      } else {
        addToast({ title: t(okKey) as string, color: "success" });
      }
    } catch {
      setError(errText("ERR_LATITE_NETWORK"));
    } finally {
      setBusy(false);
      await refresh(false);
    }
  };

  if (!instanceName) return null;

  const compatWarn =
    status?.installed && (status.compat === "newer-game" || status.compat === "older-game");

  return (
    <Card className={cn("shrink-0", LAYOUT.GLASS_CARD.BASE)}>
      <CardBody className="p-5 flex flex-col gap-3">
        <div className="flex flex-wrap items-center gap-3">
          <div className="flex flex-col min-w-0">
            <span className="font-semibold text-base">{t("mods.clients_title")}</span>
            <span className="text-sm text-default-500 dark:text-zinc-400">
              {t("mods.latite_credit")}
            </span>
          </div>
          <Chip size="sm" variant="flat" className="bg-default-100 dark:bg-zinc-800">
            Latite Client
          </Chip>
          {status?.installed ? (
            <Chip size="sm" color={status.enabled ? "success" : "default"} variant="flat">
              {status.version || t("mods.latite_installed")}
            </Chip>
          ) : (
            <Chip size="sm" variant="flat">{t("mods.latite_not_installed")}</Chip>
          )}
          {status?.updateAvailable && (
            <Chip size="sm" color="warning" variant="flat">
              {t("mods.latite_update_available", { version: status.latestVersion })}
            </Chip>
          )}
          <div className="ms-auto flex items-center gap-2">
            {status?.installed && (
              <Switch
                size="sm"
                isSelected={status.enabled}
                isDisabled={busy}
                onValueChange={(v) =>
                  void act(() => SetLatiteEnabled(instanceName, v), "mods.latite_toggled")
                }
                aria-label={t("mods.latite_enabled") as string}
              />
            )}
            <Button
              size="sm"
              variant="flat"
              className="bg-default-100 dark:bg-zinc-800"
              startContent={<FiRefreshCw />}
              isDisabled={busy}
              onPress={() => void refresh(true)}
            >
              {t("mods.latite_check")}
            </Button>
            <Button
              size="sm"
              color="primary"
              startContent={busy ? <Spinner size="sm" color="white" /> : <FiDownload />}
              isDisabled={busy || (status?.installed && !status?.updateAvailable)}
              onPress={() =>
                void act(
                  () => InstallLatite(instanceName),
                  status?.installed ? "mods.latite_updated" : "mods.latite_installed_ok",
                )
              }
            >
              {status?.installed ? t("mods.latite_update") : t("mods.latite_install")}
            </Button>
            {status?.installed && (
              <Button
                size="sm"
                variant="flat"
                color="danger"
                startContent={<FiTrash2 />}
                isDisabled={busy}
                onPress={() => void act(() => UninstallLatite(instanceName), "mods.latite_removed")}
              >
                {t("mods.latite_uninstall")}
              </Button>
            )}
            <Button
              size="sm"
              variant="light"
              startContent={<FiExternalLink />}
              onPress={() => Browser.OpenURL(status?.repoUrl || "https://github.com/LatiteClient/Latite")}
            >
              GitHub
            </Button>
          </div>
        </div>
        <p className="text-sm text-default-500 dark:text-zinc-400">{t("mods.latite_desc")}</p>
        {status?.supportedGame && (
          <p className="text-xs text-default-500 dark:text-zinc-400">
            {t("mods.latite_supported_game", {
              supported: status.supportedGame,
              game: status.gameVersion || "—",
            })}
          </p>
        )}
        {compatWarn && (
          <div className="flex items-start gap-2 rounded-md bg-warning-50 dark:bg-warning-900/20 border border-warning-200 dark:border-warning-800 px-3 py-2 text-sm text-warning-800 dark:text-warning-200">
            <FiAlertTriangle className="mt-0.5 shrink-0" />
            <span>{t("mods.latite_compat_warn")}</span>
          </div>
        )}
        {error && <p className="text-sm text-danger">{error}</p>}
      </CardBody>
    </Card>
  );
};
