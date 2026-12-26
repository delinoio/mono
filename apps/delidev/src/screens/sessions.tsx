// SPDX-License-Identifier: Apache-2.0
import { createClient } from "@connectrpc/connect";
import { useTransport, useQuery as useRpc } from "@connectrpc/connect-query";
import {
  AgentVendor,
  SessionState,
  PermissionMode,
} from "@delino/sandcrew-protos/v1/common_pb";
import { AgentActivity } from "@delino/sandcrew-protos/v1/bridge_pb";
import { OrganizationService } from "@delino/sandcrew-protos/v1/organization_pb";
import {
  SessionService,
  type TranscriptEvent,
} from "@delino/sandcrew-protos/v1/session_pb";
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { Button } from "delino-ui/button";
import { Select, SelectOption } from "delino-ui/select";
import { useRef, useState, useEffect, type ReactNode } from "react";
import { pages, uuidV7 } from "../api.ts";
import { useI18n, type MessageKey } from "../i18n.ts";
import { hrefOf, Link, navigate } from "../router.tsx";
import { Failure } from "../ui/failure.tsx";
import { List, Row } from "../ui/screen.tsx";

const states: MessageKey[] = [
  "enum.unknown",
  "enum.sessionState.queued",
  "enum.sessionState.starting",
  "enum.sessionState.running",
  "enum.sessionState.waitingForInput",
  "enum.sessionState.pausing",
  "enum.sessionState.paused",
  "enum.sessionState.resumeQueued",
  "enum.sessionState.resuming",
  "enum.sessionState.disconnected",
  "enum.sessionState.ended",
];
const vendors: Record<number, string> = {
  [AgentVendor.CLAUDE_CODE]: "Claude Code",
  [AgentVendor.OPENAI_CODEX]: "OpenAI Codex",
};

export function Sessions({
  organizationId,
  inbox,
}: {
  organizationId: string;
  inbox: boolean;
}) {
  const { t } = useI18n();
  const service = createClient(SessionService, useTransport());
  const sessions = useQuery({
    queryKey: ["sessions", organizationId, inbox],
    refetchInterval: 10000,
    queryFn: ({ signal }) =>
      pages(signal, async (pageToken) => {
        const { sessions: items, nextPageToken } = await service.listSessions(
          {
            organizationId,
            pageToken,
            owner: { case: "ownedByCaller", value: true },
            states: inbox
              ? [
                  SessionState.WAITING_FOR_INPUT,
                  SessionState.PAUSING,
                  SessionState.PAUSED,
                ]
              : [],
          },
          { signal },
        );
        return { items, nextPageToken };
      }),
  });
  return (
    <>
      {!inbox ? (
        <Link
          className="text-link"
          to={hrefOf("sessions", organizationId, "new")}
        >
          + {t("nav.newSession")}
        </Link>
      ) : null}
      {sessions.isError ? (
        <Failure error={sessions.error} retry={sessions.refetch} />
      ) : !sessions.data ? (
        <p>{t("common.loading")}</p>
      ) : sessions.data.length ? (
        <List>
          {sessions.data.map((s) => (
            <Row
              key={s.sessionId}
              to={hrefOf("sessions", organizationId, s.sessionId)}
              title={s.label || t("session.untitled")}
              detail={vendors[s.vendor] ?? t("enum.unknown")}
              end={t(states[s.state] ?? "enum.unknown")}
            />
          ))}
        </List>
      ) : (
        <p>{t(inbox ? "inbox.empty" : "sessions.empty.mine")}</p>
      )}
    </>
  );
}

// Reuse the UUID after an uncertain response. Editing the request starts a
// separate action. A successful action always consumes its ID.
function useRequestIds() {
  const ids = useRef(new Map<string, string>());
  return {
    forInput(key: string) {
      const id = ids.current.get(key) ?? uuidV7();
      ids.current.set(key, id);
      return id;
    },
    done(key: string) {
      ids.current.delete(key);
    },
  };
}

export function NewSession({ organizationId }: { organizationId: string }) {
  const { t } = useI18n();
  const transport = useTransport();
  const [vendor, setVendor] = useState(AgentVendor.CLAUDE_CODE);
  const [profile, setProfile] = useState("");
  const [message, setMessage] = useState("");
  const ids = useRequestIds();
  const profiles = useQuery({
    queryKey: ["profiles", organizationId],
    queryFn: ({ signal }) =>
      pages(signal, async (pageToken) => {
        const { profiles, nextPageToken } = await createClient(
          OrganizationService,
          transport,
        ).listRunnerProfiles({ organizationId, pageToken }, { signal });
        return {
          items: profiles.filter((p) => p.allowed && p.selectable),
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
  if (!profiles.data)
    return profiles.isError ? (
      <Failure error={profiles.error} retry={profiles.refetch} />
    ) : (
      <p>{t("common.loading")}</p>
    );
  if (!profiles.data.length) return <p>{t("newSession.noProfile.title")}</p>;
  return (
    <form
      className="card"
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
      <p>
        {t("chat.options.permissions")} · {t("enum.permissionMode.autoApprove")}
      </p>
      <label>
        {t("newSession.firstMessage")}
        <textarea
          required
          value={message}
          disabled={start.isPending}
          onChange={(e) => setMessage(e.target.value)}
        />
      </label>
      {start.isError ? <Failure error={start.error} /> : null}
      <Button
        type="submit"
        disabled={
          start.isPending ||
          !message.trim() ||
          !profiles.data.some((p) => p.runnerProfileId === runnerProfileId)
        }
      >
        {t("sessions.empty.start")}
      </Button>
    </form>
  );
}

// Waiting for input can mean either an idle agent or a suspended turn.
// Unknown activity values leave the last recognized bridge state in effect.
function hasRunningTurn(events: TranscriptEvent[]): boolean {
  for (let i = events.length - 1; i >= 0; i--) {
    const { event } = events[i];
    if (event.case !== "sessionState") continue;
    switch (event.value.state) {
      case AgentActivity.WORKING:
      case AgentActivity.WAITING_FOR_PERMISSION:
        return true;
      case AgentActivity.STARTING:
      case AgentActivity.IDLE:
        return false;
    }
  }
  return false;
}

interface Target {
  organizationId: string;
  sessionId: string;
}
export function Chat(target: Target) {
  const { t } = useI18n();
  const service = createClient(SessionService, useTransport());
  const [message, setMessage] = useState("");
  const ids = useRequestIds();
  const client = useQueryClient();
  const metadata = useRpc(SessionService.method.getSession, target, {
    refetchInterval: 5000,
  });
  const session = metadata.data?.session;
  const key = ["events", target];
  const events = useQuery({
    queryKey: key,
    refetchInterval: 4000,
    queryFn: async ({ signal }) => {
      const previous = client.getQueryData<TranscriptEvent[]>(key) ?? [];
      let cursor = previous.at(-1)?.sequence ?? 0n;
      const fresh: TranscriptEvent[] = [];
      for (;;) {
        signal.throwIfAborted();
        const page = await service.listSessionEvents(
          { ...target, afterSequence: cursor },
          { signal },
        );
        fresh.push(...page.events);
        if (page.nextSequence === 0n) return previous.concat(fresh);
        if (page.nextSequence <= cursor)
          throw new Error("Invalid transcript cursor");
        cursor = page.nextSequence;
      }
    },
  });
  const action = useMutation({
    mutationFn: async (
      input:
        | { text: string }
        | { stop: true }
        | { permissionRequestId: string; optionId: string },
    ) => {
      const key = JSON.stringify(input);
      const args = { ...target, clientMessageId: ids.forInput(key) };
      if ("text" in input)
        await service.sendMessage({ ...args, text: input.text });
      else if ("stop" in input) await service.cancelTurn(args);
      else await service.answerPermission({ ...args, ...input });
      ids.done(key);
    },
    onSuccess: (_, input) => {
      if ("text" in input) setMessage((old) => (old === input.text ? "" : old));
      void events.refetch();
      void metadata.refetch();
    },
  });
  if (metadata.isError || !session)
    return metadata.isError || metadata.data ? (
      <Failure error={metadata.error} retry={metadata.refetch} />
    ) : (
      <p>{t("common.loading")}</p>
    );
  const active = session.state !== SessionState.ENDED;
  const canStop =
    (session.state === SessionState.RUNNING ||
      session.state === SessionState.WAITING_FOR_INPUT) &&
    hasRunningTurn(events.data ?? []);
  return (
    <>
      <h2>{session.label || t("session.untitled")}</h2>
      <p>
        {vendors[session.vendor]} · {t(states[session.state] ?? "enum.unknown")}{" "}
        ·{" "}
        {t(
          session.permissionMode === PermissionMode.ASK
            ? "enum.permissionMode.ask"
            : "enum.permissionMode.autoApprove",
        )}
      </p>
      {events.isError ? (
        <Failure error={events.error} retry={events.refetch} />
      ) : !events.data ? (
        <p>{t("common.loading")}</p>
      ) : (
        <Transcript
          events={events.data}
          pending={action.isPending}
          active={active}
          answer={(permissionRequestId, optionId) =>
            action.mutate({ permissionRequestId, optionId })
          }
        />
      )}
      {action.isError ? <Failure error={action.error} /> : null}
      {active ? (
        <form
          onSubmit={(e) => {
            e.preventDefault();
            if (message.trim() && !action.isPending)
              action.mutate({ text: message });
          }}
        >
          <label>
            {t("chat.composer.label")}
            <textarea
              value={message}
              onChange={(e) => setMessage(e.target.value)}
            />
          </label>
          <div className="buttons">
            <Button
              type="submit"
              disabled={action.isPending || !message.trim()}
            >
              {t("chat.composer.send")}
            </Button>
            {canStop ? (
              <Button
                type="button"
                disabled={action.isPending}
                onClick={() => action.mutate({ stop: true })}
              >
                {t("chat.composer.stop")}
              </Button>
            ) : null}
          </div>
        </form>
      ) : null}
    </>
  );
}

function Transcript({
  events,
  pending,
  active,
  answer,
}: {
  events: TranscriptEvent[];
  pending: boolean;
  active: boolean;
  answer: (id: string, option: string) => void;
}) {
  const { t } = useI18n();
  const list = useRef<HTMLOListElement>(null);
  const follow = useRef(true);
  useEffect(() => {
    const el = list.current;
    if (el && follow.current) el.scrollTop = el.scrollHeight;
  }, [events]);
  const answered = new Set(
    events.flatMap(({ event }) =>
      event.case === "permissionResponse"
        ? [event.value.permissionRequestId]
        : [],
    ),
  );
  const rows: ReactNode[] = [];
  let text = "",
    mine = false;
  function flush() {
    if (!text) return;
    rows.push(
      <li key={rows.length} data-mine={mine ? "" : undefined}>
        <strong>{t(mine ? "chat.userMessage" : "chat.agentMessage")}</strong>
        {"\n"}
        {text}
      </li>,
    );
    text = "";
  }
  for (const { event } of events) {
    if (
      event.case === "userMessageChunk" ||
      event.case === "agentMessageChunk"
    ) {
      const user = event.case === "userMessageChunk";
      if (mine !== user) flush();
      mine = user;
      const block = event.value.content?.block;
      if (block?.case === "text") text += block.value;
      continue;
    }
    flush();
    if (event.case === "toolCall" || event.case === "toolCallUpdate") {
      const content =
        event.case === "toolCall"
          ? event.value.content
          : event.value.content?.items;
      if (event.value.title)
        rows.push(<li key={rows.length}>{event.value.title}</li>);
      for (const { content: item } of content ?? [])
        if (item.case === "diff")
          rows.push(
            <li key={rows.length}>
              <details>
                <summary>{item.value.path}</summary>
                <pre>
                  − {item.value.oldText}
                  {"\n"}+ {item.value.newText}
                </pre>
              </details>
            </li>,
          );
    }
    if (
      event.case === "permissionRequest" &&
      active &&
      !answered.has(event.value.permissionRequestId)
    ) {
      const request = event.value;
      rows.push(
        <li key={rows.length}>
          <p>
            {t("chat.permission.asks", {
              subject:
                request.toolCall?.title || t("chat.permission.aToolCall"),
            })}
          </p>
          <pre>{request.toolCall?.rawInput}</pre>
          <div className="buttons">
            {request.options.map((o) => (
              <Button
                key={o.optionId}
                disabled={pending}
                onClick={() => answer(request.permissionRequestId, o.optionId)}
              >
                {o.name}
              </Button>
            ))}
          </div>
        </li>,
      );
    }
    if (event.case === "bridgeError" || event.case === "inputRejected")
      rows.push(
        <li key={rows.length} role="alert">
          {t("error.internal")}
        </li>,
      );
  }
  flush();
  return rows.length ? (
    <ol
      className="transcript"
      ref={list}
      onScroll={(e) => {
        const el = e.currentTarget;
        follow.current = el.scrollHeight - el.scrollTop - el.clientHeight < 32;
      }}
    >
      {rows}
    </ol>
  ) : (
    <p>{t("chat.transcript.empty")}</p>
  );
}
