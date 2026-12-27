// SPDX-License-Identifier: Apache-2.0
import type { Transport } from "@delino/byoa-protocol/transport";
import {
  type AgentId,
  AgentSetup,
  ByoaProvider,
  type RunResult,
  RunStatus,
  RunView,
  useRun,
} from "@delino/byoa-react";
import { createTauriTransport } from "@delino/byoa-tauri";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Banner, BannerVariant } from "delino-ui/banner";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { EmptyState } from "delino-ui/empty-state";
import { PageHeader } from "delino-ui/page-header";
import { Select, SelectOption } from "delino-ui/select";
import { Textarea } from "delino-ui/textarea";
import { toast } from "delino-ui/toast";
import { useCallback, useEffect, useMemo, useState } from "react";
import { useI18n } from "../i18n.ts";
import { call } from "../ipc.ts";
import { hrefOf, Link } from "../router.tsx";
import { SectionCard } from "../ui/screen.tsx";
import { useWorkspace } from "../workspace-context.tsx";

const BYOA_DIRS_KEY = ["byoa-allowed-dirs"];

export function useAllowedDirs() {
  const queryClient = useQueryClient();
  const list = useQuery({
    queryKey: BYOA_DIRS_KEY,
    queryFn: async () => {
      try {
        return await call<string[]>("byoa_dirs_read");
      } catch {
        return [];
      }
    },
  });
  const add = useMutation({
    mutationFn: () => call<string[]>("byoa_dirs_add"),
    onSuccess: (next) => queryClient.setQueryData(BYOA_DIRS_KEY, next),
  });
  const remove = useMutation({
    mutationFn: (path: string) => call<string[]>("byoa_dirs_remove", { path }),
    onSuccess: (next) => queryClient.setQueryData(BYOA_DIRS_KEY, next),
  });
  return { list, add, remove };
}

export function AllowedFoldersCard({
  disabled = false,
}: {
  disabled?: boolean;
} = {}) {
  const { t } = useI18n();
  const { list, add, remove } = useAllowedDirs();
  const dirs = list.data ?? [];

  return (
    <SectionCard
      title={t("byoa.folders.title")}
      count={dirs.length}
      action={
        <Button
          type="button"
          size={ButtonSize.Small}
          disabled={disabled || add.isPending}
          onClick={() => {
            if (disabled) return;
            const previous = new Set(dirs);
            add.mutate(undefined, {
              onSuccess: (next) => {
                if (next.some((dir) => !previous.has(dir))) {
                  toast.success(t("byoa.folders.added"));
                }
              },
              onError: () => toast.error(t("error.internal")),
            });
          }}
        >
          + {t("byoa.folders.add")}
        </Button>
      }
    >
      <p className="muted section-lead">{t("byoa.folders.description")}</p>
      {dirs.length === 0 ? (
        <EmptyState title={t("byoa.folders.empty")} />
      ) : (
        <ul className="list" aria-label={t("byoa.folders.title")}>
          {dirs.map((dir) => (
            <li key={dir} className="list-row">
              <span className="list-title mono">{dir}</span>
              <Button
                variant={ButtonVariant.Secondary}
                size={ButtonSize.Small}
                disabled={disabled || remove.isPending}
                onClick={() => {
                  if (!disabled) remove.mutate(dir);
                }}
              >
                {t("common.remove")}
              </Button>
            </li>
          ))}
        </ul>
      )}
    </SectionCard>
  );
}

export function LocalAgentsWorkspace({
  transport: transportOverride,
}: {
  transport?: Transport;
} = {}) {
  const { t } = useI18n();
  const workspace = useWorkspace();
  const { list } = useAllowedDirs();
  const dirs = list.data ?? [];
  const [runActive, setRunActive] = useState(false);
  // Re-create the BYOA provider when the allowed directories list changes so
  // the new connection picks up the updated Rust sidecar policy, but defer
  // replacement while a local run is active so it is not cancelled mid-run.
  const desiredProviderKey = dirs.join("\n");
  const [providerKey, setProviderKey] = useState(desiredProviderKey);
  if (!runActive && providerKey !== desiredProviderKey) {
    setProviderKey(desiredProviderKey);
  }
  const defaultTransport = useMemo(() => createTauriTransport(), []);
  const transport = transportOverride ?? defaultTransport;
  const openLoginUrl = useCallback(
    (url: string) => {
      void call("byoa_open_login_url", { url }).catch(() =>
        toast.error(t("error.internal")),
      );
    },
    [t],
  );

  if (!workspace.isDesktop) {
    return (
      <div className="section-stack">
        <PageHeader title={t("sessions.localAgents")} />
        <Banner variant={BannerVariant.Info} role="status">
          {t("byoa.desktopOnly")}
        </Banner>
      </div>
    );
  }

  return (
    <div className="section-stack">
      <PageHeader
        breadcrumb={
          <div className="breadcrumb">
            <Link className="breadcrumb-link" to={hrefOf("sessions")}>
              ← {t("nav.sessions")}
            </Link>
            <span aria-hidden="true">/</span>
            <span>BYOA</span>
          </div>
        }
        title={t("sessions.localAgents")}
        description={t("byoa.intro")}
        meta={<Badge variant={BadgeVariant.AccentSubtle}>BYOA</Badge>}
      />
      <AllowedFoldersCard disabled={runActive} />
      <ByoaProvider
        key={providerKey}
        transport={transport}
        openUrl={openLoginUrl}
      >
        <LocalAgentRunner directories={dirs} onBusyChange={setRunActive} />
      </ByoaProvider>
    </div>
  );
}

export function isLocalRunBusy(status: RunStatus): boolean {
  return (
    status === RunStatus.Starting ||
    status === RunStatus.Running ||
    status === RunStatus.WaitingForPermission
  );
}

export function resumableSessionId(
  run: Pick<RunResult, "sessionId" | "request">,
  agent: AgentId,
  workingDirectory: string,
): string | undefined {
  if (!run.sessionId || !run.request) return undefined;
  return run.request.agent === agent &&
    run.request.workingDirectory === workingDirectory
    ? run.sessionId
    : undefined;
}

function LocalAgentRunner({
  directories,
  onBusyChange,
}: {
  directories: string[];
  onBusyChange: (busy: boolean) => void;
}) {
  const { t } = useI18n();
  const [agent, setAgent] = useState<AgentId>();
  const [directory, setDirectory] = useState("");
  const [prompt, setPrompt] = useState("");
  const run = useRun();

  const activeDir = directory || directories[0] || "";
  const busy = isLocalRunBusy(run.status);

  useEffect(() => {
    onBusyChange(busy);
  }, [busy, onBusyChange]);

  useEffect(() => () => onBusyChange(false), [onBusyChange]);

  return (
    <div className="two-col-grid">
      <SectionCard title={t("byoa.agents.title")}>
        <AgentSetup value={agent} onValueChange={setAgent} />
      </SectionCard>
      <SectionCard title={t("byoa.run.title")}>
        {directories.length === 0 ? (
          <EmptyState title={t("byoa.run.needFolder")} />
        ) : (
          <form
            className="form"
            onSubmit={(event) => {
              event.preventDefault();
              if (!agent || !activeDir || !prompt.trim() || busy) return;
              onBusyChange(true);
              run.start({
                agent,
                workingDirectory: activeDir,
                prompt: prompt.trim(),
                sessionId: resumableSessionId(run, agent, activeDir),
              });
              setPrompt("");
            }}
          >
            <Select
              label={t("byoa.run.folder")}
              value={activeDir}
              onValueChange={(value) => setDirectory(value ?? "")}
              disabled={busy}
            >
              {directories.map((dir) => (
                <SelectOption key={dir} value={dir} label={dir}>
                  {dir}
                </SelectOption>
              ))}
            </Select>
            <Textarea
              label={t("chat.composer.label")}
              placeholder={t("byoa.run.placeholder")}
              value={prompt}
              onValueChange={setPrompt}
              autoResize
              rows={3}
              disabled={busy}
            />
            <div className="form-actions">
              {busy ? (
                <Button
                  type="button"
                  variant={ButtonVariant.Danger}
                  onClick={() => run.cancel()}
                >
                  {t("chat.composer.stop")}
                </Button>
              ) : null}
              <Button
                type="submit"
                disabled={busy || !agent || !activeDir || !prompt.trim()}
              >
                {t("byoa.run.start")}
              </Button>
            </div>
          </form>
        )}
        <RunView run={run} className="byoa-run-view" />
      </SectionCard>
    </div>
  );
}
