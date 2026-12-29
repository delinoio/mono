// SPDX-License-Identifier: Apache-2.0
import { createClient } from "@connectrpc/connect";
import { useTransport } from "@connectrpc/connect-query";
import {
  AgentVendor,
  PermissionMode,
  SessionState,
} from "@delino/sandcrew-protos/v1/common_pb";
import { OrganizationService } from "@delino/sandcrew-protos/v1/organization_pb";
import { SessionService } from "@delino/sandcrew-protos/v1/session_pb";
import { useInfiniteQuery, useMutation, useQuery } from "@tanstack/react-query";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { EmptyState } from "delino-ui/empty-state";
import { PageHeader } from "delino-ui/page-header";
import { Select, SelectOption } from "delino-ui/select";
import { StatCard, StatGrid, StatTone } from "delino-ui/stat-card";
import { Textarea } from "delino-ui/textarea";
import { toast } from "delino-ui/toast";
import { useMemo, useState } from "react";
import { pages, useRequestIds } from "../api.ts";
import { useI18n } from "../i18n.ts";
import { call } from "../ipc.ts";
import { hrefOf, Link, navigate } from "../router.tsx";
import { Failure } from "../ui/failure.tsx";
import { ChevronIcon, LoadingList } from "../ui/screen.tsx";
import { useWorkspace } from "../workspace-context.tsx";
import { useAllowedDirs } from "./local-agents.tsx";
import { Chat } from "./session-chat.tsx";
import { sessionStateTone, states, vendors } from "./session-labels.ts";

enum SessionFilter {
  All = "all",
  Cloud = "cloud",
  Local = "local",
  NeedsInput = "needs-input",
}

export function Sessions({
  organizationId,
  organizationName,
  selectedSessionId,
}: {
  organizationId: string;
  organizationName: string;
  selectedSessionId?: string;
}) {
  const { t, lang } = useI18n();
  const workspace = useWorkspace();
  const transport = useTransport();
  const service = useMemo(
    () => createClient(SessionService, transport),
    [transport],
  );
  const [filter, setFilter] = useState<SessionFilter>(SessionFilter.All);
  const allowedDirs = useAllowedDirs();

  const sessions = useInfiniteQuery({
    queryKey: ["sessions", organizationId, false],
    refetchInterval: 10000,
    initialPageParam: "",
    queryFn: async ({ pageParam, signal }) => {
      const { sessions: items, nextPageToken } = await service.listSessions(
        {
          organizationId,
          pageToken: pageParam,
          pageSize: 200,
          owner: { case: "ownedByCaller", value: true },
          states: [],
        },
        { signal },
      );
      return { items, nextPageToken };
    },
    getNextPageParam: (page) => page.nextPageToken || undefined,
  });

  const sessionItems = useMemo(
    () => sessions.data?.pages.flatMap((page) => page.items) ?? [],
    [sessions.data],
  );
  const partialSessions = sessions.hasNextPage || sessions.isFetchNextPageError;

  const formatNumber = useMemo(
    () => new Intl.NumberFormat(lang).format,
    [lang],
  );

  const summary = useMemo(() => {
    let active = 0;
    let needsInput = 0;
    let paused = 0;
    let ended = 0;
    for (const s of sessionItems) {
      if (s.state === SessionState.WAITING_FOR_INPUT) needsInput++;
      else if (
        s.state === SessionState.PAUSED ||
        s.state === SessionState.PAUSING
      )
        paused++;
      else if (s.state === SessionState.ENDED) ended++;
      else active++;
    }
    return { active, needsInput, paused, ended };
  }, [sessionItems]);

  const filteredSessions = useMemo(() => {
    const list = sessionItems;
    if (filter === SessionFilter.Local) return [];
    if (filter === SessionFilter.NeedsInput) {
      return list.filter(
        (s) =>
          s.state === SessionState.WAITING_FOR_INPUT ||
          s.state === SessionState.PAUSED ||
          s.state === SessionState.PAUSING,
      );
    }
    return list;
  }, [sessionItems, filter]);

  const showLocalSection =
    workspace.isDesktop &&
    (filter === SessionFilter.All || filter === SessionFilter.Local);

  // When a specific session is selected, show the 3-pane cockpit on desktop
  // (session list rail + active chat + collapsible context inspector).
  if (selectedSessionId) {
    return (
      <div className="cockpit-layout">
        <aside className="cockpit-list-pane" aria-label={t("nav.sessions")}>
          <div className="cockpit-list-header">
            <h2 className="cockpit-list-title">{t("nav.sessions")}</h2>
            <Button
              size={ButtonSize.Small}
              variant={ButtonVariant.Secondary}
              onClick={() =>
                navigate(hrefOf("sessions", organizationId, "new"))
              }
            >
              + {t("common.new")}
            </Button>
          </div>
          <SessionFilterBar
            filter={filter}
            setFilter={setFilter}
            isDesktop={workspace.isDesktop}
            needsInputCount={summary.needsInput}
          />
          {sessions.isError && !sessions.data ? (
            <Failure error={sessions.error} retry={sessions.refetch} />
          ) : !sessions.data ? (
            <LoadingList rows={4} />
          ) : (
            <ul className="cockpit-session-list">
              {filteredSessions.map((s) => (
                <li key={s.sessionId}>
                  <Link
                    to={hrefOf("sessions", organizationId, s.sessionId)}
                    className={
                      s.sessionId === selectedSessionId
                        ? "cockpit-session-item cockpit-session-item-active"
                        : "cockpit-session-item"
                    }
                    aria-current={
                      s.sessionId === selectedSessionId ? "page" : undefined
                    }
                  >
                    <span className="cockpit-session-name">
                      {s.label || t("session.untitled")}
                    </span>
                    <span className="cockpit-session-meta">
                      <span>
                        Cloud · {vendors[s.vendor] ?? t("enum.unknown")}
                      </span>
                      <Badge variant={sessionStateTone(s.state)}>
                        {t(states[s.state] ?? "enum.unknown")}
                      </Badge>
                    </span>
                  </Link>
                </li>
              ))}
              {showLocalSection ? (
                <li>
                  <Link
                    to={hrefOf("sessions", "local")}
                    className="cockpit-session-item"
                  >
                    <span className="cockpit-session-name">
                      {t("sessions.localAgents")}
                    </span>
                    <span className="cockpit-session-meta">
                      <span>
                        Local · BYOA ({(allowedDirs.list.data ?? []).length})
                      </span>
                      <Badge variant={BadgeVariant.AccentSubtle}>BYOA</Badge>
                    </span>
                  </Link>
                </li>
              ) : null}
            </ul>
          )}
          {sessions.isFetchNextPageError ? (
            <Failure
              error={sessions.error}
              retry={() => void sessions.fetchNextPage()}
            />
          ) : null}
          {sessions.hasNextPage ? (
            <Button
              variant={ButtonVariant.Secondary}
              disabled={sessions.isFetchingNextPage}
              onClick={() => void sessions.fetchNextPage()}
            >
              {sessions.isFetchingNextPage
                ? t("common.loading")
                : t("common.loadMore")}
            </Button>
          ) : null}
        </aside>
        <Chat
          key={`${organizationId}:${selectedSessionId}`}
          organizationId={organizationId}
          organizationName={organizationName}
          product="SandCrew"
          sessionId={selectedSessionId}
        />
      </div>
    );
  }

  return (
    <div className="section-stack">
      <PageHeader
        breadcrumb={
          <div className="breadcrumb">
            <span>SandCrew</span>
            <span aria-hidden="true">/</span>
            <span>{organizationName}</span>
          </div>
        }
        title={t("nav.sessions")}
        description={t("auth.intro")}
        action={
          <div className="header-action-row">
            {workspace.isDesktop ? (
              <Button
                variant={ButtonVariant.Secondary}
                onClick={() => navigate(hrefOf("sessions", "local"))}
              >
                {t("sessions.localAgents")}
              </Button>
            ) : null}
            <Button
              onClick={() =>
                navigate(hrefOf("sessions", organizationId, "new"))
              }
            >
              {t("nav.newSession")}
            </Button>
          </div>
        }
      />

      <SessionFilterBar
        filter={filter}
        setFilter={setFilter}
        isDesktop={workspace.isDesktop}
        needsInputCount={summary.needsInput}
      />

      {sessions.isError && !sessions.data ? (
        <Failure error={sessions.error} retry={sessions.refetch} />
      ) : !sessions.data ? (
        <LoadingList rows={4} />
      ) : (
        <>
          {sessionItems.length > 0 ? (
            <StatGrid className="kpi-grid">
              <StatCard
                label={t("sessions.kpi.active")}
                value={`${formatNumber(summary.active)}${partialSessions ? "+" : ""}`}
                tone={summary.active > 0 ? StatTone.Success : StatTone.Default}
              />
              <StatCard
                label={t("sessions.kpi.needsInput")}
                value={`${formatNumber(summary.needsInput)}${partialSessions ? "+" : ""}`}
                tone={
                  summary.needsInput > 0 ? StatTone.Warning : StatTone.Default
                }
              />
              <StatCard
                label={t("sessions.kpi.paused")}
                value={`${formatNumber(summary.paused)}${partialSessions ? "+" : ""}`}
              />
              <StatCard
                label={t("sessions.kpi.ended")}
                value={`${formatNumber(summary.ended)}${partialSessions ? "+" : ""}`}
              />
            </StatGrid>
          ) : null}

          {filteredSessions.length > 0 ? (
            <ul className="list" aria-label={t("nav.sessions")}>
              {filteredSessions.map((s) => (
                <li key={s.sessionId} className="list-row list-row-link">
                  <Link
                    className="list-link"
                    to={hrefOf("sessions", organizationId, s.sessionId)}
                  >
                    <span className="list-main">
                      <span className="list-title">
                        {s.state === SessionState.WAITING_FOR_INPUT ? (
                          <span className="attention-dot" aria-hidden="true" />
                        ) : null}
                        <span>{s.label || t("session.untitled")}</span>
                      </span>
                      <span className="list-sub">
                        Cloud · {vendors[s.vendor] ?? t("enum.unknown")}
                      </span>
                    </span>
                    <span className="list-end">
                      <Badge variant={sessionStateTone(s.state)}>
                        {t(states[s.state] ?? "enum.unknown")}
                      </Badge>
                      <ChevronIcon />
                    </span>
                  </Link>
                </li>
              ))}
            </ul>
          ) : filter !== SessionFilter.Local ? (
            <EmptyState
              title={t("sessions.empty.mine")}
              action={
                <Button
                  onClick={() =>
                    navigate(hrefOf("sessions", organizationId, "new"))
                  }
                >
                  {t("sessions.empty.start")}
                </Button>
              }
            />
          ) : null}

          {sessions.isFetchNextPageError ? (
            <Failure
              error={sessions.error}
              retry={() => void sessions.fetchNextPage()}
            />
          ) : null}
          {sessions.hasNextPage ? (
            <Button
              variant={ButtonVariant.Secondary}
              disabled={sessions.isFetchingNextPage}
              onClick={() => void sessions.fetchNextPage()}
            >
              {sessions.isFetchingNextPage
                ? t("common.loading")
                : t("common.loadMore")}
            </Button>
          ) : null}

          {showLocalSection ? (
            <div className="section">
              <div className="section-header">
                <div className="section-title-group">
                  <h2 className="section-title">{t("sessions.localAgents")}</h2>
                  <Badge variant={BadgeVariant.AccentSubtle}>BYOA</Badge>
                </div>
                <Button
                  size={ButtonSize.Small}
                  variant={ButtonVariant.Secondary}
                  onClick={() => navigate(hrefOf("sessions", "local"))}
                >
                  {t("common.open")}
                </Button>
              </div>
              <p className="muted">
                {t("byoa.summary", {
                  count: formatNumber((allowedDirs.list.data ?? []).length),
                })}
              </p>
            </div>
          ) : null}
        </>
      )}
    </div>
  );
}

function SessionFilterBar({
  filter,
  setFilter,
  isDesktop,
  needsInputCount,
}: {
  filter: SessionFilter;
  setFilter: (next: SessionFilter) => void;
  isDesktop: boolean;
  needsInputCount: number;
}) {
  const { t } = useI18n();
  const chips: { id: SessionFilter; label: string }[] = [
    { id: SessionFilter.All, label: t("filter.all") },
    { id: SessionFilter.Cloud, label: t("sessions.filter.cloud") },
    ...(isDesktop
      ? [{ id: SessionFilter.Local, label: t("sessions.filter.local") }]
      : []),
    {
      id: SessionFilter.NeedsInput,
      label:
        needsInputCount > 0
          ? `${t("sessions.kpi.needsInput")} (${needsInputCount})`
          : t("sessions.kpi.needsInput"),
    },
  ];
  return (
    <div
      className="filter-chip-row"
      role="group"
      aria-label={t("filter.label")}
    >
      {chips.map((chip) => (
        <button
          key={chip.id}
          type="button"
          className={
            filter === chip.id
              ? "filter-chip filter-chip-active"
              : "filter-chip"
          }
          aria-pressed={filter === chip.id}
          onClick={() => setFilter(chip.id)}
        >
          {chip.label}
        </button>
      ))}
    </div>
  );
}

export function NewSession({
  organizationId,
  organizationName,
  product,
}: {
  organizationId: string;
  organizationName: string;
  product: string;
}) {
  const { t } = useI18n();
  const transport = useTransport();
  const [vendor, setVendor] = useState(AgentVendor.CLAUDE_CODE);
  const [profile, setProfile] = useState("");
  const [permissionMode, setPermissionMode] = useState(
    PermissionMode.AUTO_APPROVE,
  );
  const [message, setMessage] = useState("");
  const ids = useRequestIds();
  const profiles = useQuery({
    queryKey: ["profiles", organizationId],
    queryFn: ({ signal }) =>
      pages(signal, async (pageToken) => {
        const { profiles: list, nextPageToken } = await createClient(
          OrganizationService,
          transport,
        ).listRunnerProfiles({ organizationId, pageToken }, { signal });
        return {
          items: list.filter((p) => p.allowed && p.selectable),
          nextPageToken,
        };
      }),
  });
  const runnerProfileId = profile || profiles.data?.[0]?.runnerProfileId;
  const start = useMutation({
    mutationFn: async () => {
      const input = {
        organizationId,
        runnerProfileId,
        vendor,
        permissionMode,
        firstMessage: message,
      };
      const { session } = await createClient(
        SessionService,
        transport,
      ).createSession({
        ...input,
        clientRequestId: ids.forInput(JSON.stringify(input)),
      });
      if (!session?.sessionId) throw new Error("Missing session");
      return session.sessionId;
    },
  });

  return (
    <div className="section-stack">
      <PageHeader
        breadcrumb={
          <div className="breadcrumb">
            <Link
              className="breadcrumb-link"
              to={hrefOf("sessions", organizationId)}
            >
              ← {t("nav.sessions")}
            </Link>
            <span aria-hidden="true">/</span>
            <span>{product}</span>
            <span aria-hidden="true">/</span>
            <span>{organizationName}</span>
          </div>
        }
        title={t("nav.newSession")}
        description={t("auth.intro")}
      />
      {!profiles.data ? (
        profiles.isError ? (
          <Failure error={profiles.error} retry={profiles.refetch} />
        ) : (
          <LoadingList rows={2} />
        )
      ) : !profiles.data.length ? (
        <EmptyState
          title={t("newSession.noProfile.title")}
          action={
            <Button
              variant={ButtonVariant.Secondary}
              onClick={() => {
                // Native runner profile management lands in the Compute workspace
                // layer; open SandRun in the browser so users can configure
                // profiles directly until that screen is wired up.
                void call("sand_console", {
                  product: "sandrun",
                  organizationId,
                }).catch(() => toast.error(t("error.internal")));
              }}
            >
              {t("compute.manageProfiles")}
            </Button>
          }
        />
      ) : (
        <form
          className="form new-session-form"
          onSubmit={(e) => {
            e.preventDefault();
            if (!start.isPending && message.trim() && runnerProfileId)
              start.mutate(undefined, {
                onSuccess: (id) =>
                  navigate(hrefOf("sessions", organizationId, id), {
                    replace: true,
                  }),
              });
          }}
        >
          <section className="section form-card">
            <Textarea
              label={t("newSession.firstMessage")}
              required
              autoFocus
              autoResize
              rows={4}
              value={message}
              disabled={start.isPending}
              onValueChange={setMessage}
            />
          </section>
          <section className="section form-card">
            <div className="field-row">
              <Select
                label={t("newSession.agent")}
                value={String(vendor)}
                onValueChange={(v) => {
                  if (v) setVendor(Number(v));
                }}
                disabled={start.isPending}
              >
                {Object.entries(vendors).map(([id, name]) => (
                  <SelectOption key={id} value={id} label={name}>
                    {name}
                  </SelectOption>
                ))}
              </Select>
              <Select
                label={t("newSession.runnerProfile")}
                value={runnerProfileId}
                onValueChange={(v) => setProfile(v ?? "")}
                disabled={start.isPending}
              >
                {profiles.data.map((p) => (
                  <SelectOption
                    key={p.runnerProfileId}
                    value={p.runnerProfileId}
                    label={p.name}
                  >
                    {p.name}
                  </SelectOption>
                ))}
              </Select>
              <Select
                label={t("chat.options.permissions")}
                value={String(permissionMode)}
                onValueChange={(v) => {
                  if (v) setPermissionMode(Number(v));
                }}
                disabled={start.isPending}
              >
                <SelectOption
                  value={String(PermissionMode.AUTO_APPROVE)}
                  label={t("enum.permissionMode.autoApprove")}
                >
                  {t("enum.permissionMode.autoApprove")}
                </SelectOption>
                <SelectOption
                  value={String(PermissionMode.ASK)}
                  label={t("enum.permissionMode.ask")}
                >
                  {t("enum.permissionMode.ask")}
                </SelectOption>
              </Select>
            </div>
          </section>
          {start.isError ? <Failure error={start.error} /> : null}
          <div className="form-actions">
            <Button
              type="button"
              variant={ButtonVariant.Secondary}
              disabled={start.isPending}
              onClick={() => navigate(hrefOf("sessions", organizationId))}
            >
              {t("common.cancel")}
            </Button>
            <Button
              type="submit"
              disabled={
                start.isPending ||
                !message.trim() ||
                !profiles.data.some(
                  (p) => p.runnerProfileId === runnerProfileId,
                )
              }
            >
              {t("sessions.empty.start")}
            </Button>
          </div>
        </form>
      )}
    </div>
  );
}
