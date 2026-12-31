// SPDX-License-Identifier: Apache-2.0
import type { Transport } from "@delino/byoa-protocol/transport";
import {
  AccountKind,
  type AgentId,
  AgentSetup,
  AgentState,
  type ByoaError,
  ByoaProvider,
  ErrorCode,
  type Messages,
  type RunResult,
  RunStatus,
  RunView,
  ToolCallStatus,
  ToolKind,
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
import { type Translate, useI18n } from "../i18n.ts";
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
  const { t, lang } = useI18n();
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
  const byoaMessages = useMemo(() => createByoaMessages(t, lang), [t, lang]);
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
        messages={byoaMessages}
        openUrl={openLoginUrl}
      >
        <LocalAgentRunner directories={dirs} onBusyChange={setRunActive} />
      </ByoaProvider>
    </div>
  );
}

function formatRetryTime(time: Date, lang: string): string {
  const today = new Date().toDateString() === time.toDateString();
  return today
    ? time.toLocaleTimeString(lang, { timeStyle: "short" })
    : time.toLocaleString(lang, { dateStyle: "medium", timeStyle: "short" });
}

function byoaFailureDetail(
  t: Translate,
  lang: string,
  agent: string,
  error: ByoaError | undefined,
): string {
  switch (error?.code) {
    case undefined:
      return t("byoa.msg.runDetail.stopped");
    case ErrorCode.USAGE_LIMIT_REACHED:
      return error.retryTime
        ? t("byoa.msg.runDetail.retryAfter", {
            time: formatRetryTime(error.retryTime, lang),
          })
        : "";
    case ErrorCode.LOGIN_REQUIRED:
      return t("byoa.msg.runDetail.loginRequired", { agent });
    case ErrorCode.AGENT_NOT_INSTALLED:
      return t("byoa.msg.runDetail.notInstalled", { agent });
    case ErrorCode.AGENT_INCOMPATIBLE:
      return t("byoa.msg.runDetail.incompatible", { agent });
    case ErrorCode.NOT_FOUND:
      return t("byoa.msg.runDetail.notFound", { agent });
    case ErrorCode.DIRECTORY_NOT_ALLOWED:
      return t("byoa.msg.runDetail.directoryNotAllowed");
    case ErrorCode.AUTO_APPROVE_NOT_ALLOWED:
      return t("byoa.msg.runDetail.autoApproveNotAllowed");
    case ErrorCode.INVALID_REQUEST:
      return t("byoa.msg.runDetail.invalidRequest", { agent });
    default:
      return t("byoa.msg.runDetail.unexpected", { agent });
  }
}

export function createByoaMessages(t: Translate, lang: string): Messages {
  const terminalHint = () => t("byoa.msg.terminalCommandHint");
  return {
    setupTitle: t("byoa.msg.setupTitle"),
    loading: t("byoa.msg.loading"),
    noAgents: t("byoa.msg.noAgents"),
    checkAgain: t("byoa.msg.checkAgain"),
    setUp: t("byoa.msg.setUp"),
    update: t("byoa.msg.update"),
    showLogin: t("byoa.msg.logIn"),
    close: t("byoa.msg.close"),
    copy: t("common.copy"),
    copied: t("byoa.msg.copied"),
    cancel: t("common.cancel"),

    commandMissingTitle: t("byoa.msg.commandMissingTitle"),
    commandMissingDetail: t("byoa.msg.commandMissingDetail"),
    commandIncompatibleTitle: t("byoa.msg.commandIncompatibleTitle"),
    commandIncompatibleDetail: t("byoa.msg.commandIncompatibleDetail"),
    connectionFailedTitle: t("byoa.msg.connectionFailedTitle"),
    connectionFailedDetail: t("byoa.msg.connectionFailedDetail"),

    agentStatus: ({ state, version, minimumVersion, account }) => {
      switch (state) {
        case AgentState.NotInstalled:
          return t("byoa.msg.agentStatus.notInstalled");
        case AgentState.Incompatible:
          return t("byoa.msg.agentStatus.incompatible", {
            version,
            minimumVersion,
          });
        case AgentState.LoggedOut:
          return t("byoa.msg.agentStatus.loggedOut");
        case AgentState.LoggingIn:
          return t("byoa.msg.agentStatus.loggingIn");
        case AgentState.Unknown:
          return t("byoa.msg.agentStatus.unknown");
        case AgentState.Ready: {
          const plan = account?.planName
            ? t("byoa.msg.agentStatus.plan", { plan: account.planName })
            : "";
          const details = [plan, account?.displayName].filter(Boolean);
          if (details.length > 0) return details.join(", ");
          switch (account?.kind) {
            case AccountKind.SUBSCRIPTION:
              return t("byoa.msg.agentStatus.subscription");
            case AccountKind.API_KEY:
              return t("byoa.msg.agentStatus.apiKey");
            default:
              return t("byoa.msg.agentStatus.ready");
          }
        }
      }
    },
    installHint: terminalHint,
    updateHint: terminalHint,
    ownLoginHint: (agent) => t("byoa.msg.ownLoginHint", { agent }),

    logIn: t("byoa.msg.logIn"),
    loginStarting: t("byoa.msg.loginStarting"),
    loginBrowserHint: t("byoa.msg.loginBrowserHint"),
    loginBrowserOpenedHint: t("byoa.msg.loginBrowserOpenedHint"),
    loginCodeHint: t("byoa.msg.loginCodeHint"),
    openLoginPage: t("byoa.msg.openLoginPage"),
    copyCode: t("byoa.msg.copyCode"),
    loginError: (error, agent) => {
      switch (error.code) {
        case ErrorCode.LOGIN_FAILED:
          return t("byoa.msg.loginError.failed", { agent });
        case ErrorCode.LOGIN_IN_PROGRESS:
          return t("byoa.msg.loginError.inProgress", { agent });
        default:
          return t("byoa.msg.loginError.noResponse", { agent });
      }
    },

    logOut: t("byoa.msg.logOut"),
    loggingOut: t("byoa.msg.loggingOut"),
    logOutHint: (agent) => t("byoa.msg.logOutHint", { agent }),
    keepLoggedIn: t("byoa.msg.keepLoggedIn"),

    reasoning: t("byoa.msg.reasoning"),
    output: t("byoa.msg.output"),
    truncated: t("byoa.msg.truncated"),
    workingDirectoryOutsideRun: t("byoa.msg.workingDirectoryOutsideRun"),
    toolAction: (kind) => {
      switch (kind) {
        case ToolKind.READ:
          return t("byoa.msg.toolAction.read");
        case ToolKind.EDIT:
          return t("byoa.msg.toolAction.edit");
        case ToolKind.SEARCH:
          return t("byoa.msg.toolAction.search");
        case ToolKind.EXECUTE:
          return t("byoa.msg.toolAction.execute");
        case ToolKind.FETCH:
          return t("byoa.msg.toolAction.fetch");
        default:
          return t("byoa.msg.toolAction.use");
      }
    },
    toolStatus: (status) => {
      switch (status) {
        case ToolCallStatus.COMPLETED:
          return t("byoa.msg.toolStatus.completed");
        case ToolCallStatus.FAILED:
          return t("byoa.msg.toolStatus.failed");
        case ToolCallStatus.IN_PROGRESS:
          return t("byoa.msg.toolStatus.inProgress");
        default:
          return t("byoa.msg.toolStatus.waiting");
      }
    },
    permissionTitle: (agent, kind) => {
      switch (kind) {
        case ToolKind.EXECUTE:
          return t("byoa.msg.permissionTitle.execute", { agent });
        case ToolKind.EDIT:
          return t("byoa.msg.permissionTitle.edit", { agent });
        case ToolKind.READ:
          return t("byoa.msg.permissionTitle.read", { agent });
        case ToolKind.FETCH:
          return t("byoa.msg.permissionTitle.fetch", { agent });
        default:
          return t("byoa.msg.permissionTitle.other", { agent });
      }
    },
    stop: t("chat.composer.stop"),
    runStatus: (status, agent, error) => {
      switch (status) {
        case RunStatus.Idle:
          return "";
        case RunStatus.Starting:
          return t("byoa.msg.runStatus.starting", { agent });
        case RunStatus.Running:
          return t("byoa.msg.runStatus.running", { agent });
        case RunStatus.WaitingForPermission:
          return t("byoa.msg.runStatus.waitingForPermission");
        case RunStatus.Completed:
          return t("byoa.msg.runStatus.completed");
        case RunStatus.Refused:
          return t("byoa.msg.runStatus.refused");
        case RunStatus.LimitReached:
          return t("byoa.msg.runStatus.limitReached", { agent });
        case RunStatus.Rejected:
          return t("byoa.msg.runStatus.rejected", { agent });
        case RunStatus.Cancelled:
          return t("byoa.msg.runStatus.cancelled");
        case RunStatus.Failed:
          return error?.code === ErrorCode.USAGE_LIMIT_REACHED
            ? t("byoa.msg.runStatus.usageLimit", { agent })
            : t("byoa.msg.runStatus.failed");
      }
    },
    runDetail: (status, agent, error) => {
      switch (status) {
        case RunStatus.Cancelled:
          return t("byoa.msg.runDetail.cancelled", { agent });
        case RunStatus.LimitReached:
          return t("byoa.msg.runDetail.limitReached");
        case RunStatus.Failed:
          return byoaFailureDetail(t, lang, agent, error);
        default:
          return "";
      }
    },
  };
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
