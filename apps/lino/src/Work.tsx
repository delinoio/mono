// SPDX-License-Identifier: Apache-2.0
import { createConnectQueryKey } from "@connectrpc/connect-query";
import { useQueryClient } from "@tanstack/react-query";
import {
  LinoService,
  TaskAction,
  TaskStatus,
  type Briefing as Finding,
  type GetHomeResponse,
  type Settings as Preferences,
  type Task,
} from "@delino/lino-protos/v1/lino_pb";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Banner, BannerVariant } from "delino-ui/banner";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { Card } from "delino-ui/card";
import { EmptyState } from "delino-ui/empty-state";
import { Meter } from "delino-ui/meter";
import { StatCard, StatGrid, StatTone } from "delino-ui/stat-card";
import { type ChangeEvent, useState } from "react";
import { useI18n, type MessageKey } from "./i18n.ts";
import { Sources } from "./Memories.tsx";
import {
  Confirm,
  DateTime,
  External,
  Failure,
  Icon,
  IconName,
  LanguageMenu,
  RichText,
  StepperInput,
  SwitchRow,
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

const taskBadgeVariants: Record<TaskStatus, BadgeVariant> = {
  [TaskStatus.UNSPECIFIED]: BadgeVariant.Neutral,
  [TaskStatus.ACTIVE]: BadgeVariant.Success,
  [TaskStatus.PAUSED]: BadgeVariant.Warning,
  [TaskStatus.STOPPED]: BadgeVariant.Neutral,
  [TaskStatus.COMPLETED]: BadgeVariant.AccentSubtle,
};

interface OpenMemory {
  openMemory: (id: string) => void;
}

// Copy before reversing until every supported webview has toReversed.
function newestFirst<T>(items: readonly T[]) {
  return [...items].reverse();
}

export function Tasks({
  data,
  selected,
  openMemory,
}: OpenMemory & { data: GetHomeResponse; selected: string }) {
  const { t, lang } = useI18n();
  const { tasks } = data;
  const ordered = newestFirst(tasks).sort(
    (a, b) => Number(b.taskId === selected) - Number(a.taskId === selected),
  );
  const modelLimit = data.settings?.dailyModelTurns ?? 0;
  const researchLimit = data.settings?.dailyResearchTurns ?? 0;

  return (
    <section className="lino-page">
      <div className="lino-summary-block">
        <StatGrid className="lino-stat-grid">
          <StatCard
            label={t("task.pending")}
            value={data.pendingCount.toLocaleString(lang)}
            tone={data.pendingCount > 0 ? StatTone.Accent : StatTone.Default}
          />
          <StatCard
            label={t("task.running")}
            value={data.runningCount.toLocaleString(lang)}
            tone={data.runningCount > 0 ? StatTone.Success : StatTone.Default}
          />
          <StatCard
            label={t("task.modelUsage")}
            value={`${data.modelTurns.toLocaleString(lang)} / ${modelLimit.toLocaleString(lang)}`}
            meter={
              modelLimit > 0 ? (
                <Meter
                  label={t("task.modelUsage")}
                  className="lino-stat-meter"
                  value={Math.min(data.modelTurns, modelLimit)}
                  min={0}
                  max={modelLimit}
                />
              ) : undefined
            }
          />
          <StatCard
            label={t("task.researchUsage")}
            value={`${data.researchTurns.toLocaleString(lang)} / ${researchLimit.toLocaleString(lang)}`}
            meter={
              researchLimit > 0 ? (
                <Meter
                  label={t("task.researchUsage")}
                  className="lino-stat-meter"
                  value={Math.min(data.researchTurns, researchLimit)}
                  min={0}
                  max={researchLimit}
                />
              ) : undefined
            }
          />
        </StatGrid>
        <small className="lino-muted">{t("settings.utc")}</small>
        {data.blockedReason && (
          <Banner variant={BannerVariant.Warning}>{data.blockedReason}</Banner>
        )}
      </div>

      {!tasks.length && (
        <EmptyState
          icon={<Icon name={IconName.Tasks} size={32} />}
          title={t("nav.tasks")}
          description={t("task.empty")}
        />
      )}
      {ordered.map((task) => (
        <TaskDetail
          key={task.taskId}
          task={task}
          highlighted={task.taskId === selected}
          openMemory={openMemory}
        />
      ))}
    </section>
  );
}

function TaskDetail({
  task,
  highlighted,
  openMemory,
}: OpenMemory & { task: Task; highlighted: boolean }) {
  const { t, lang } = useI18n();
  const [editing, setEditing] = useState(false);
  const [stopOpener, setStopOpener] = useState<HTMLElement>();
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
    <Card
      className={
        highlighted ? "lino-section-card lino-highlighted" : "lino-section-card"
      }
      aria-label={task.condition}
    >
      <div className="lino-card-header">
        <div className="lino-line">
          <Badge
            variant={taskBadgeVariants[task.status] ?? BadgeVariant.Neutral}
          >
            {t(taskLabels[task.status] ?? "common.unavailable")}
          </Badge>
          <DateTime at={task.createdAt} />
        </div>
        {ongoing && !editing && (
          <fieldset disabled={action.isPending} className="lino-card-tools">
            <Button
              type="button"
              variant={ButtonVariant.Secondary}
              size={ButtonSize.Small}
              onClick={() => setEditing(true)}
            >
              {t("common.edit")}
            </Button>
            <Button
              type="button"
              variant={ButtonVariant.Secondary}
              size={ButtonSize.Small}
              onClick={() =>
                change(paused ? TaskAction.RESUME : TaskAction.PAUSE)
              }
            >
              {t(paused ? "common.resume" : "common.pause")}
            </Button>
            <Button
              type="button"
              variant={ButtonVariant.Danger}
              size={ButtonSize.Small}
              onClick={(event) => setStopOpener(event.currentTarget)}
            >
              {t("common.stop")}
            </Button>
          </fieldset>
        )}
      </div>

      {editing && ongoing ? (
        <form
          className="lino-stack"
          onSubmit={(e) => {
            e.preventDefault();
            change(
              TaskAction.EDIT,
              String(new FormData(e.currentTarget).get("condition")),
            );
          }}
        >
          <label className="lino-field">
            <span className="lino-field-label">{t("task.condition")}</span>
            <textarea
              className="lino-textarea"
              name="condition"
              rows={3}
              required
              autoFocus
              defaultValue={task.condition}
            />
          </label>
          <div className="lino-line">
            <Button
              type="submit"
              variant={ButtonVariant.Primary}
              size={ButtonSize.Small}
              disabled={action.isPending}
            >
              {t("common.save")}
            </Button>
            <Button
              type="button"
              variant={ButtonVariant.Secondary}
              size={ButtonSize.Small}
              onClick={() => setEditing(false)}
            >
              {t("common.cancel")}
            </Button>
          </div>
        </form>
      ) : (
        <h2 className="lino-card-headline">{task.condition}</h2>
      )}

      {task.blockedReason && (
        <Banner variant={BannerVariant.Warning} title={t("task.blocked")}>
          <RichText text={task.blockedReason} />
        </Banner>
      )}

      {task.lastResult && (
        <div className="lino-inset">
          <span className="lino-eyebrow">{t("task.result")}</span>
          <RichText text={task.lastResult} />
        </div>
      )}

      <dl className="lino-meta-grid">
        <div>
          <dt>{t("task.lastCheck")}</dt>
          <dd>
            {task.lastCheck ? (
              <DateTime at={task.lastCheck} />
            ) : (
              t("task.never")
            )}
          </dd>
        </div>
        <div>
          <dt>{t("task.lastSuccess")}</dt>
          <dd>
            {task.lastSuccess ? (
              <DateTime at={task.lastSuccess} />
            ) : (
              t("task.never")
            )}
          </dd>
        </div>
        {task.nextCheck && ongoing && !paused && (
          <div>
            <dt>{t("task.next")}</dt>
            <dd>
              <DateTime at={task.nextCheck} />
            </dd>
          </div>
        )}
        {task.deadline && (
          <div>
            <dt>{t("task.deadline")}</dt>
            <dd>
              <DateTime at={task.deadline} />
            </dd>
          </div>
        )}
        <div>
          <dt>{t("task.checks")}</dt>
          <dd>{task.checkCount.toLocaleString(lang)}</dd>
        </div>
      </dl>

      <Sources ids={task.memoryIds} onOpen={openMemory} />

      {task.history.length > 0 && (
        <details className="lino-disclosure">
          <summary>{t("task.history")}</summary>
          <div className="lino-timeline">
            {newestFirst(task.history).map((event, i) => (
              <div className="lino-timeline-item" key={i}>
                <div className="lino-line">
                  <DateTime at={event.at} />
                  <strong className="lino-timeline-event">{event.event}</strong>
                  {event.sessionId && (
                    <code className="lino-mono-tag">
                      SandCrew · {event.sessionId}
                    </code>
                  )}
                </div>
                {event.detail && <RichText text={event.detail} />}
              </div>
            ))}
          </div>
        </details>
      )}

      {action.isError && <Failure error={action.error} />}

      {stopOpener && (
        <Confirm
          title={t("task.stop")}
          action={t("common.stop")}
          opener={stopOpener}
          close={() => setStopOpener(undefined)}
          confirm={() => change(TaskAction.STOP)}
        />
      )}
    </Card>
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
    <section className="lino-page">
      {!items.length && (
        <EmptyState
          icon={<Icon name={IconName.Briefing} size={32} />}
          title={t("nav.briefing")}
          description={t("brief.empty")}
        />
      )}
      {action.isError && <Failure error={action.error} />}
      {newestFirst(items)
        .sort((a, b) => score(b) - score(a))
        .map((item) => {
          const classes = [
            "lino-section-card",
            "lino-briefing-card",
            item.urgent && !item.read ? "urgent" : "",
            item.read ? "read" : "",
          ]
            .filter(Boolean)
            .join(" ");
          return (
            <Card className={classes} key={item.briefingId}>
              <div className="lino-line">
                {!item.read && (
                  <span className="lino-unread-dot" aria-hidden="true" />
                )}
                {item.urgent && (
                  <Badge variant={BadgeVariant.DangerSubtle}>
                    {t("brief.urgent")}
                  </Badge>
                )}
                <DateTime at={item.createdAt} />
              </div>
              <RichText text={item.text} />
              {item.evidence && (
                <div className="lino-inset">
                  <span className="lino-eyebrow">{t("brief.evidence")}</span>
                  <RichText text={item.evidence} />
                </div>
              )}
              <Sources ids={item.memoryIds} onOpen={openMemory} />
              {(item.taskId || !item.read) && (
                <div className="lino-card-footer">
                  <div>
                    {item.taskId && (
                      <Button
                        type="button"
                        variant={ButtonVariant.Secondary}
                        size={ButtonSize.Small}
                        onClick={() => openTask(item.taskId)}
                      >
                        {t("brief.task")}
                      </Button>
                    )}
                  </div>
                  {!item.read && (
                    <Button
                      type="button"
                      variant={ButtonVariant.Secondary}
                      size={ButtonSize.Small}
                      disabled={action.isPending}
                      onClick={() =>
                        action.mutate(() =>
                          client.markRead({ briefingId: item.briefingId }),
                        )
                      }
                    >
                      <Icon name={IconName.Check} size={14} />
                      {t("brief.read")}
                    </Button>
                  )}
                </div>
              )}
            </Card>
          );
        })}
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
      <StepperInput
        label={t(label)}
        min={min}
        max={max}
        disabled={action.isPending}
        {...input(name)}
      />
    );
  }

  return (
    <section className="lino-page">
      <form
        className="lino-stack"
        onChange={() => {
          if (!action.isPending) action.reset();
        }}
        onSubmit={(e) => {
          e.preventDefault();
          const form = new FormData(e.currentTarget);
          action.mutate(() => save(form), { onSuccess: () => setEdits({}) });
        }}
      >
        <fieldset disabled={action.isPending} className="lino-stack">
          <Card className="lino-section-card">
            <SwitchRow
              name="proactive"
              label={t("settings.proactive")}
              checked={edits.proactive ?? settings.proactive}
              disabled={action.isPending}
              onChange={(checked) => setEdits({ ...edits, proactive: checked })}
            />
            <label className="lino-field">
              <span className="lino-field-label">{t("settings.topics")}</span>
              <textarea
                className="lino-textarea"
                {...input("topics")}
                rows={3}
              />
            </label>
          </Card>

          <Card className="lino-section-card">
            <p className="lino-muted">
              {t("settings.modelHelp")} {t("settings.utc")}
            </p>
            <div className="lino-columns">
              {field("dailyModelTurns")}
              {field("dailyResearchTurns")}
              {field("maxConcurrent")}
            </div>
          </Card>

          <Card className="lino-section-card">
            <div className="lino-card-intro">
              <h2>{t("settings.quiet")}</h2>
              <p className="lino-muted">{t("settings.quietHelp")}</p>
            </div>
            <div className="lino-columns">
              {field("quietStart")}
              {field("quietEnd")}
              <label className="lino-field">
                <span className="lino-field-label">{t("settings.zone")}</span>
                <input className="lino-input" required {...input("timeZone")} />
                <small className="lino-muted">{t("settings.zoneHelp")}</small>
              </label>
            </div>
            <div className="lino-line">
              <Button
                type="submit"
                variant={ButtonVariant.Primary}
                disabled={action.isPending}
              >
                {t("common.save")}
              </Button>
              {action.isSuccess && (
                <Badge variant={BadgeVariant.Success} role="status">
                  {t("common.saved")}
                </Badge>
              )}
            </div>
          </Card>
        </fieldset>
        {action.isError && <Failure error={action.error} />}
      </form>

      <Card className="lino-section-card">
        <div className="lino-card-footer">
          <div className="lino-line">
            <LanguageMenu compact />
            <External
              url="https://accounts.delino.io"
              label={t("auth.account")}
              button
            />
          </div>
          <Button
            type="button"
            variant={ButtonVariant.Secondary}
            size={ButtonSize.Small}
            onClick={signOut}
          >
            {t("auth.signOut")}
          </Button>
        </div>
      </Card>
    </section>
  );
}
