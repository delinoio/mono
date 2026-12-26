// SPDX-License-Identifier: Apache-2.0
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { useQueryClient } from "@tanstack/react-query";
import {
  LinoService,
  TaskAction,
  TaskStatus,
  type Task,
  type GetHomeResponse,
  type Briefing as Finding,
  type Settings as Preferences,
} from "@delino/lino-protos/v1/lino_pb";
import { type ChangeEvent, useState } from "react";
import { useI18n, type MessageKey } from "./i18n.ts";
import { Sources } from "./Memories.tsx";
import {
  Confirm,
  DateTime,
  External,
  Failure,
  LanguageMenu,
  RichText,
  useAction,
  useLino,
} from "./shared.tsx";

const taskLabels: Record<TaskStatus, MessageKey> = {
  [TaskStatus.UNSPECIFIED]: "common.unavailable",
  [TaskStatus.ACTIVE]: "task.active",
  [TaskStatus.PAUSED]: "task.paused",
  [TaskStatus.STOPPED]: "task.stopped",
  [TaskStatus.COMPLETED]: "task.completed",
};

interface OpenMemory {
  openMemory: (id: string) => void;
}

export function Tasks({
  data,
  selected,
  openMemory,
}: OpenMemory & { data: GetHomeResponse; selected: string }) {
  const { t, lang } = useI18n();
  const { tasks } = data;
  const ordered = tasks
    .toReversed()
    .sort(
      (a, b) => Number(b.taskId === selected) - Number(a.taskId === selected),
    );
  return (
    <section className="page">
      <details open={data.pendingCount > 0}>
        <summary>
          {t("task.pending")} · {data.pendingCount.toLocaleString(lang)}
        </summary>
        {data.blockedReason && <p className="notice">{data.blockedReason}</p>}
        <dl>
          <dt>{t("task.running")}</dt>
          <dd>{data.runningCount.toLocaleString(lang)}</dd>
          <dt>{t("task.modelUsage")}</dt>
          <dd>
            {data.modelTurns.toLocaleString(lang)} /{" "}
            {data.settings?.dailyModelTurns.toLocaleString(lang)}
          </dd>
          <dt>{t("task.researchUsage")}</dt>
          <dd>
            {data.researchTurns.toLocaleString(lang)} /{" "}
            {data.settings?.dailyResearchTurns.toLocaleString(lang)}
          </dd>
        </dl>
        <small>{t("settings.utc")}</small>
      </details>
      {!tasks.length && <p className="empty">{t("task.empty")}</p>}
      {ordered.map((task) => (
        <TaskDetail key={task.taskId} task={task} openMemory={openMemory} />
      ))}
    </section>
  );
}

function TaskDetail({ task, openMemory }: OpenMemory & { task: Task }) {
  const { t, lang } = useI18n();
  const [editing, setEditing] = useState(false);
  const [stopping, setStopping] = useState(false);
  const action = useAction();
  const client = useLino();
  const paused = task.status === TaskStatus.PAUSED;
  const ongoing = paused || task.status === TaskStatus.ACTIVE;
  const change = (operation: TaskAction, condition = "") =>
    action.mutate(
      () =>
        client.updateTask({
          taskId: task.taskId,
          action: operation,
          condition,
        }),
      { onSuccess: () => setEditing(false) },
    );
  return (
    <article className="record">
      <div className="line">
        <span className="status">
          {t(taskLabels[task.status] ?? "common.unavailable")}
        </span>
        <DateTime at={task.createdAt} />
      </div>
      {editing && ongoing ? (
        <form
          className="stack"
          onSubmit={(e) => {
            e.preventDefault();
            change(
              TaskAction.EDIT,
              String(new FormData(e.currentTarget).get("condition")),
            );
          }}
        >
          <label>
            {t("task.condition")}
            <textarea
              name="condition"
              rows={3}
              required
              autoFocus
              defaultValue={task.condition}
            />
          </label>
          <div className="line">
            <button className="primary" disabled={action.isPending}>
              {t("common.save")}
            </button>
            <button type="button" onClick={() => setEditing(false)}>
              {t("common.cancel")}
            </button>
          </div>
        </form>
      ) : (
        <h2>{task.condition}</h2>
      )}
      {task.blockedReason && (
        <div className="notice">
          <strong>{t("task.blocked")}</strong>
          <RichText text={task.blockedReason} />
        </div>
      )}
      {task.lastResult && (
        <div>
          <strong>{t("task.result")}</strong>
          <RichText text={task.lastResult} />
        </div>
      )}
      <dl>
        <dt>{t("task.lastCheck")}</dt>
        <dd>
          {task.lastCheck ? <DateTime at={task.lastCheck} /> : t("task.never")}
        </dd>
        <dt>{t("task.lastSuccess")}</dt>
        <dd>
          {task.lastSuccess ? (
            <DateTime at={task.lastSuccess} />
          ) : (
            t("task.never")
          )}
        </dd>
        {task.nextCheck && ongoing && !paused && (
          <>
            <dt>{t("task.next")}</dt>
            <dd>
              <DateTime at={task.nextCheck} />
            </dd>
          </>
        )}
        {task.deadline && (
          <>
            <dt>{t("task.deadline")}</dt>
            <dd>
              <DateTime at={task.deadline} />
            </dd>
          </>
        )}
        <dt>{t("task.checks")}</dt>
        <dd>{task.checkCount.toLocaleString(lang)}</dd>
      </dl>
      <Sources ids={task.memoryIds} onOpen={openMemory} />
      {task.history.length > 0 && (
        <details>
          <summary>{t("task.history")}</summary>
          {task.history.toReversed().map((event, i) => (
            <div className="history" key={i}>
              <DateTime at={event.at} /> · {event.event}
              {event.detail && <RichText text={event.detail} />}
              {event.sessionId && <small>SandCrew · {event.sessionId}</small>}
            </div>
          ))}
        </details>
      )}
      {action.isError && <Failure />}
      {ongoing && !editing && (
        <fieldset disabled={action.isPending} className="line">
          <button onClick={() => setEditing(true)}>{t("common.edit")}</button>
          <button
            onClick={() =>
              change(paused ? TaskAction.RESUME : TaskAction.PAUSE)
            }
          >
            {t(paused ? "common.resume" : "common.pause")}
          </button>
          <button className="danger" onClick={() => setStopping(true)}>
            {t("common.stop")}
          </button>
        </fieldset>
      )}
      {stopping && (
        <Confirm
          title={t("task.stop")}
          action={t("common.stop")}
          close={() => setStopping(false)}
          confirm={() => change(TaskAction.STOP)}
        />
      )}
    </article>
  );
}

export function Briefing({
  items,
  openMemory,
  openTask,
}: OpenMemory & { items: Finding[]; openTask: (id: string) => void }) {
  const { t } = useI18n();
  const client = useLino();
  const action = useAction();
  const score = (b: Finding) => (b.read ? 0 : b.urgent ? 2 : 1);
  return (
    <section className="page">
      {!items.length && <p className="empty">{t("brief.empty")}</p>}
      {action.isError && <Failure />}
      {items
        .toReversed()
        .sort((a, b) => score(b) - score(a))
        .map((item) => (
          <article className="record" key={item.briefingId}>
            <div className="line">
              {!item.read && <span className="dot" />}
              {item.urgent && (
                <strong className="danger">{t("brief.urgent")}</strong>
              )}
              <DateTime at={item.createdAt} />
            </div>
            <RichText text={item.text} />
            {item.evidence && (
              <div className="original">
                <strong>{t("brief.evidence")}</strong>
                <RichText text={item.evidence} />
              </div>
            )}
            <Sources ids={item.memoryIds} onOpen={openMemory} />
            <div className="line">
              {item.taskId && (
                <button onClick={() => openTask(item.taskId)}>
                  {t("brief.task")}
                </button>
              )}
              {!item.read && (
                <button
                  disabled={action.isPending}
                  onClick={() =>
                    action.mutate(() =>
                      client.markRead({ briefingId: item.briefingId }),
                    )
                  }
                >
                  {t("brief.read")}
                </button>
              )}
            </div>
          </article>
        ))}
    </section>
  );
}

const numeric = {
  maxConcurrent: ["settings.concurrent", 1, 8],
  dailyModelTurns: ["settings.model", 0, 1000],
  dailyResearchTurns: ["settings.research", 0, 1000],
  quietStart: ["settings.start", 0, 23],
  quietEnd: ["settings.end", 0, 23],
} as const;

type TextSetting = keyof typeof numeric | "topics" | "timeZone";
type Edits = Partial<Record<TextSetting, string> & { proactive: boolean }>;

export function Settings({
  settings,
  signOut,
}: {
  settings: Preferences;
  signOut: () => void;
}) {
  const { t } = useI18n();
  const client = useLino();
  const action = useAction();
  const cache = useQueryClient();
  const [edits, setEdits] = useState<Edits>({});
  function saved(name: keyof Edits) {
    if (name === "proactive") return settings.proactive;
    if (name === "topics") return settings.topics.join("\n");
    if (name === "timeZone") return settings.timeZone || "UTC";
    return String(settings[name]);
  }
  // A reverted edit or a matching refresh returns that field to server control.
  const synced = (Object.keys(edits) as (keyof Edits)[]).filter(
    (name) => edits[name] === saved(name),
  );
  if (synced.length) {
    const remaining = { ...edits };
    for (const name of synced) delete remaining[name];
    setEdits(remaining);
  }
  async function save(form: FormData) {
    const value = (key: keyof typeof numeric) => Number(form.get(key));
    const response = await client.updateSettings({
      settings: {
        proactive: form.has("proactive"),
        topics: String(form.get("topics"))
          .split("\n")
          .map((s) => s.trim())
          .filter(Boolean),
        maxConcurrent: value("maxConcurrent"),
        dailyModelTurns: value("dailyModelTurns"),
        dailyResearchTurns: value("dailyResearchTurns"),
        quietStart: value("quietStart"),
        quietEnd: value("quietEnd"),
        timeZone: String(form.get("timeZone")).trim(),
      },
    });
    // Keep the acknowledged settings even if the follow-up Home request fails.
    if (response.settings) {
      cache.setQueriesData<GetHomeResponse>(
        {
          queryKey: createConnectQueryKey({
            schema: LinoService.method.getHome,
            cardinality: "finite",
          }),
        },
        (home) => home && { ...home, settings: response.settings },
      );
    }
  }
  function input(name: TextSetting) {
    return {
      name,
      value: edits[name] ?? String(saved(name)),
      onChange: (e: ChangeEvent<HTMLInputElement | HTMLTextAreaElement>) =>
        setEdits({ ...edits, [name]: e.target.value }),
    };
  }
  function field(name: keyof typeof numeric) {
    const [label, min, max] = numeric[name];
    return (
      <label>
        {t(label)}
        <input type="number" {...input(name)} min={min} max={max} required />
      </label>
    );
  }
  return (
    <section className="page">
      <form
        className="stack"
        onChange={() => {
          if (!action.isPending) action.reset();
        }}
        onSubmit={(e) => {
          e.preventDefault();
          const form = new FormData(e.currentTarget);
          action.mutate(() => save(form), { onSuccess: () => setEdits({}) });
        }}
      >
        <fieldset disabled={action.isPending} className="stack">
          <label className="line">
            <input
              type="checkbox"
              name="proactive"
              checked={edits.proactive ?? settings.proactive}
              onChange={(e) =>
                setEdits({ ...edits, proactive: e.target.checked })
              }
            />
            {t("settings.proactive")}
          </label>
          <label>
            {t("settings.topics")}
            <textarea {...input("topics")} rows={3} />
          </label>
          <p>{t("settings.modelHelp")}</p>
          <div className="columns">
            {field("dailyModelTurns")}
            {field("dailyResearchTurns")}
            {field("maxConcurrent")}
          </div>
          <h2>{t("settings.quiet")}</h2>
          <p>{t("settings.quietHelp")}</p>
          <div className="columns">
            {field("quietStart")}
            {field("quietEnd")}
          </div>
          <label>
            {t("settings.zone")}
            <input required {...input("timeZone")} />
            <small>{t("settings.zoneHelp")}</small>
          </label>
          <div className="line">
            <button type="submit" className="primary">
              {t("common.save")}
            </button>
            {action.isSuccess && <span role="status">{t("common.saved")}</span>}
          </div>
        </fieldset>
        {action.isError && <Failure />}
      </form>
      <div className="line">
        <LanguageMenu />
        <External url="https://accounts.delino.io" label={t("auth.account")} />
        <button onClick={signOut}>{t("auth.signOut")}</button>
      </div>
    </section>
  );
}
