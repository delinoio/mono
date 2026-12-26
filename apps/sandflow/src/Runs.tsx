// SPDX-License-Identifier: Apache-2.0
import { timestampDate } from "@bufbuild/protobuf/wkt";
import {
  useInfiniteQuery,
  useMutation,
  useQuery,
} from "@connectrpc/connect-query";
import {
  Action,
  Kind,
  Status,
  WorkflowService,
  type Attempt,
  type Step,
  type Workflow,
} from "@delino/sandflow-protos/v1/sandflow_pb";
import { Button, ButtonVariant } from "delino-ui/button";
import { useEffect, useRef, useState } from "react";
import { suiteLink } from "./config.ts";
import { type MessageKey, useI18n } from "./i18n.ts";
import {
  DateTime,
  isJson,
  More,
  pagination,
  Problem,
  useRefresh,
} from "./ui.tsx";

const methods = WorkflowService.method;
const statuses: Record<Status, MessageKey> = {
  [Status.UNSPECIFIED]: "unknown",
  [Status.PAUSED]: "paused",
  [Status.CANCELLED]: "cancelled",
  [Status.RUNNING]: "running",
  [Status.SUCCEEDED]: "succeeded",
  [Status.WAITING]: "waiting",
};
const kinds: Record<Kind, MessageKey> = {
  [Kind.UNSPECIFIED]: "unknown",
  [Kind.AGENT]: "agent",
  [Kind.COMMAND]: "command",
  [Kind.MANAGER]: "manager",
  [Kind.EVENT]: "event",
  [Kind.APPROVAL]: "approval",
  [Kind.SLEEP]: "timer",
  [Kind.SCRIPT]: "script",
};

function State({ value }: { value: Status }) {
  const { t } = useI18n();
  return (
    <span className="state" data-state={statuses[value]}>
      {t(statuses[value] ?? "unknown")}
    </span>
  );
}

function terminal(status?: Status) {
  return status === Status.SUCCEEDED || status === Status.CANCELLED;
}

export function Runs({ workflow }: { workflow: Workflow }) {
  const { t } = useI18n();
  const { workflowId, eventName } = workflow;
  const [selected, select] = useState<string>();
  const list = useInfiniteQuery(
    methods.listRuns,
    { workflowId, pageToken: "" },
    { ...pagination, refetchInterval: 8000 },
  );
  const items = list.data?.pages.flatMap((page) => page.runs) ?? [];
  const runId = selected ?? items[0]?.runId;
  // A scheduled start must not replace a run while the owner reviews it.
  useEffect(() => {
    if (runId && !selected) select(runId);
  }, [runId, selected]);
  return (
    <div className="stack">
      <Start workflowId={workflowId} eventName={eventName} select={select} />
      <Problem error={list.error} />
      <div className="history">
        <aside className="choices">
          {items.map((item) => (
            <button
              key={item.runId}
              type="button"
              aria-current={runId === item.runId}
              onClick={() => select(item.runId)}
            >
              <State value={item.status} />
              <small>
                <DateTime value={item.createdAt} />
              </small>
              <code>{item.runId.slice(-8)}</code>
            </button>
          ))}
          <More list={list} />
        </aside>
        {runId ? (
          <Timeline
            key={runId}
            runId={runId}
            organizationId={workflow.organizationId}
          />
        ) : (
          <p role="status">{t(list.isPending ? "loading" : "noRuns")}</p>
        )}
      </div>
    </div>
  );
}

function Start({
  workflowId,
  eventName,
  select,
}: {
  workflowId: string;
  eventName: string;
  select(id: string): void;
}) {
  const { t } = useI18n();
  const refresh = useRefresh();
  const start = useMutation(methods.startRun, { onSuccess: refresh });
  const [event, setEvent] = useState(false);
  const [input, setInput] = useState("{}");
  const valid = isJson(input);
  // A response lost after commit must resolve to the original run. Rotate
  // only after acknowledgement or a change to the submitted parameters.
  const last = useRef<{ input: string; eventName: string; id: string } | null>(
    null,
  );
  return (
    <form
      className="row start"
      onSubmit={(e) => {
        e.preventDefault();
        if (start.isPending || !valid) return;
        const name = event ? eventName : "";
        if (last.current?.input !== input || last.current.eventName !== name)
          last.current = { input, eventName: name, id: requestId() };
        start.mutate(
          {
            workflowId,
            inputJson: input,
            eventName: name,
            requestId: last.current.id,
          },
          {
            onSuccess: ({ run }) => {
              if (run) {
                last.current = null;
                select(run.runId);
              }
            },
          },
        );
      }}
    >
      {eventName && (
        <label>
          {t("triggers")}
          <select
            disabled={start.isPending}
            value={event ? "event" : "manual"}
            onChange={(e) => setEvent(e.target.value === "event")}
          >
            <option value="manual">{t("manual")}</option>
            <option value="event">{eventName}</option>
          </select>
        </label>
      )}
      <label className="grow">
        {t("input")}
        <input
          className="code"
          disabled={start.isPending}
          value={input}
          onChange={(e) => setInput(e.target.value)}
          aria-invalid={!valid}
        />
      </label>
      <Button type="submit" disabled={start.isPending || !valid}>
        {t("start")}
      </Button>
      {!valid && <small>{t("invalidJson")}</small>}
      <Problem error={start.error} />
    </form>
  );
}

function requestId() {
  const ms = Date.now().toString(16).padStart(12, "0");
  const random = crypto.randomUUID();
  return ms.slice(0, 8) + "-" + ms.slice(8) + "-7" + random.slice(15);
}

type Send = (action: Action, stepId?: string, valueJson?: string) => void;
interface Controls {
  organizationId: string;
  send: Send;
  pending: boolean;
  status: Status;
}

export function Timeline({
  runId,
  organizationId,
}: {
  runId: string;
  organizationId: string;
}) {
  const { t } = useI18n();
  const refresh = useRefresh();
  const query = useQuery(
    methods.getRun,
    { runId },
    {
      refetchInterval: (query) =>
        terminal(query.state.data?.run?.status) ? false : 2500,
    },
  );
  const action = useMutation(methods.intervene, { onSuccess: refresh });
  const run = query.data?.run;
  if (!run)
    return query.isPending ? (
      <p role="status">{t("loading")}</p>
    ) : (
      <Problem error={query.error} />
    );
  const send: Send = (actionType, stepId, valueJson) => {
    if (!action.isPending)
      action.mutate({ runId, action: actionType, stepId, valueJson });
  };
  const controls = {
    organizationId: run.organizationId || organizationId,
    send,
    pending: action.isPending,
    status: run.status,
  };
  return (
    <section className="stack timeline">
      <div className="row spread">
        <h2>{t("timeline")}</h2>
        <State value={run.status} />
        {!terminal(run.status) && (
          <Button
            variant={ButtonVariant.Secondary}
            disabled={action.isPending}
            onClick={() => {
              if (window.confirm(t("cancelConfirm"))) send(Action.CANCEL);
            }}
          >
            {t("cancel")}
          </Button>
        )}
      </div>
      <small>
        <code>{run.runId}</code> · <DateTime value={run.createdAt} />
      </small>
      <Problem error={query.error ?? action.error} />
      {run.error && <p role="alert">{run.error}</p>}
      <Steps steps={run.steps} controls={controls} />
      {run.outputJson && (
        <>
          <h3>{t("result")}</h3>
          <Output json={run.outputJson} />
        </>
      )}
    </section>
  );
}

interface Branch {
  step: Step;
  children: Branch[];
  index: number;
}

export function stepTree(steps: Step[]) {
  const roots: Branch[] = [];
  const parents = new Map<string, Branch>();
  steps.forEach((step, i) => {
    const node = { step, index: i + 1, children: [] };
    // A parent must have started earlier. Keep unmatched steps visible.
    (parents.get(step.parentId)?.children ?? roots).push(node);
    parents.set(step.stepId, node);
  });
  return roots;
}

function Steps({ steps, controls }: { steps: Step[]; controls: Controls }) {
  return <Branches nodes={stepTree(steps)} controls={controls} />;
}

function Branches({
  nodes,
  controls,
}: {
  nodes: Branch[];
  controls: Controls;
}) {
  const { t } = useI18n();
  const groups: Branch[][] = [];
  for (const node of nodes) {
    const last = groups.at(-1);
    if (last && node.step.groupId && last[0].step.groupId === node.step.groupId)
      last.push(node);
    else groups.push([node]);
  }
  return (
    <ol className="steps">
      {groups.map((group) => {
        const first = group[0].step;
        const content = group.map((node) => (
          <StepItem key={node.step.stepId} node={node} controls={controls} />
        ));
        return (
          <li key={first.stepId}>
            {first.groupId ? (
              <details open>
                <summary>
                  {t("parallel")} · {first.groupId}
                </summary>
                {content}
              </details>
            ) : (
              content
            )}
          </li>
        );
      })}
    </ol>
  );
}

function StepItem({ node, controls }: { node: Branch; controls: Controls }) {
  const { t, lang } = useI18n();
  const { step, index, children } = node;
  const { send, pending, status } = controls;
  const [input, setInput] = useState("");
  const waiting = step.status === Status.WAITING && !terminal(status);
  const valid = isJson(input);
  return (
    <article className="step">
      <details open={waiting || step.status === Status.PAUSED}>
        <summary>
          <span className="number">{index.toLocaleString(lang)}</span>
          <strong>{step.name}</strong>{" "}
          <small>{t(kinds[step.kind] ?? "unknown")}</small>{" "}
          <State value={step.status} />
        </summary>
        <div className="stack compact">
          {step.payloadJson && <Output json={step.payloadJson} />}
          {step.error && <p role="alert">{step.error}</p>}
          {step.wakeAt && (
            <small>
              {t("wake")} <DateTime value={step.wakeAt} />
            </small>
          )}
          {step.attempts.map((attempt, i) => (
            <AttemptRow
              key={attempt.attemptId}
              attempt={attempt}
              index={i + 1}
              step={step}
              organizationId={controls.organizationId}
            />
          ))}
          {step.resultJson && <Output json={step.resultJson} />}
          {waiting && step.kind === Kind.APPROVAL && (
            <div className="row">
              <Button
                disabled={pending}
                onClick={() => send(Action.APPROVE, step.stepId)}
              >
                {t("approve")}
              </Button>
              <Button
                variant={ButtonVariant.Secondary}
                disabled={pending}
                onClick={() => send(Action.REJECT, step.stepId)}
              >
                {t("reject")}
              </Button>
            </div>
          )}
          {waiting && step.kind === Kind.EVENT && (
            <div className="row">
              <label className="grow">
                {t("input")}
                <input
                  className="code"
                  value={input}
                  onChange={(e) => setInput(e.target.value)}
                />
              </label>
              <Button
                disabled={pending || !valid}
                onClick={() => send(Action.EVENT, step.stepId, input)}
              >
                {t("send")}
              </Button>
              {!valid && input && <small>{t("invalidJson")}</small>}
            </div>
          )}
          {step.status === Status.PAUSED && status === Status.PAUSED && (
            <>
              <div>
                <Button
                  disabled={pending}
                  onClick={() => send(Action.RETRY, step.stepId)}
                >
                  {t("retry")}
                </Button>
              </div>
              {(step.kind === Kind.AGENT || step.kind === Kind.COMMAND) && (
                <Resolve step={step} controls={controls} />
              )}
            </>
          )}
        </div>
      </details>
      {!!children.length && (
        <details open>
          <summary>
            {t("children")} · {children.length.toLocaleString(lang)}
          </summary>
          <Branches nodes={children} controls={controls} />
        </details>
      )}
    </article>
  );
}

function AttemptRow({
  step,
  attempt,
  index,
  organizationId,
}: {
  step: Step;
  attempt: Attempt;
  index: number;
  organizationId: string;
}) {
  const { t, lang } = useI18n();
  const duration = attempt.startedAt
    ? (attempt.endedAt
        ? timestampDate(attempt.endedAt).valueOf()
        : Date.now()) - timestampDate(attempt.startedAt).valueOf()
    : undefined;
  const chat = step.kind === Kind.AGENT || step.kind === Kind.MANAGER;
  return (
    <div className="attempt">
      <small>
        {t("attempt")} {index.toLocaleString(lang)}{" "}
        {attempt.manual && t("manual")} · <DateTime value={attempt.startedAt} />
        {duration !== undefined && (
          <>
            {" "}
            ·{" "}
            {Math.max(0, duration).toLocaleString(lang, {
              style: "unit",
              unit: "millisecond",
            })}
          </>
        )}
      </small>
      {attempt.deviceId && (
        <small>
          {t("device")} <code>{attempt.deviceId}</code>
        </small>
      )}
      {attempt.sessionId &&
        (chat ? (
          <a
            href={
              suiteLink("sandcrew") +
              "/orgs/" +
              encodeURIComponent(organizationId) +
              "/sessions/" +
              encodeURIComponent(attempt.sessionId)
            }
            target="_blank"
            rel="noreferrer"
          >
            {t("conversation")} ↗
          </a>
        ) : (
          <code>{attempt.sessionId}</code>
        ))}
      {attempt.error && <p role="alert">{attempt.error}</p>}
      {attempt.outputJson && attempt.outputJson !== step.resultJson && (
        <Output json={attempt.outputJson} />
      )}
    </div>
  );
}

function Output({ json }: { json: string }) {
  let value: unknown;
  try {
    value = JSON.parse(json);
  } catch {
    return <pre>{json}</pre>;
  }
  if (
    typeof value === "object" &&
    value !== null &&
    "stdout" in value &&
    "stderr" in value &&
    "exitCode" in value &&
    typeof value.stdout === "string" &&
    typeof value.stderr === "string" &&
    typeof value.exitCode === "number"
  ) {
    return (
      <pre>
        <code>exitCode {value.exitCode}</code>
        {"\nstdout\n"}
        {value.stdout}
        {"\nstderr\n"}
        {value.stderr}
      </pre>
    );
  }
  if (
    typeof value === "object" &&
    value !== null &&
    "sessionId" in value &&
    "text" in value &&
    typeof value.text === "string"
  ) {
    return <pre>{value.text}</pre>;
  }
  return (
    <pre>
      {typeof value === "string" ? value : JSON.stringify(value, null, 2)}
    </pre>
  );
}

function Resolve({ step, controls }: { step: Step; controls: Controls }) {
  const { t } = useI18n();
  const agent = step.kind === Kind.AGENT;
  const [value, setValue] = useState(() =>
    JSON.stringify(
      agent
        ? { text: "", sessionId: "" }
        : { exitCode: 0, stdout: "", stderr: "" },
      null,
      2,
    ),
  );
  function valid() {
    if (new TextEncoder().encode(value).length > 64 * 1024 || !isJson(value))
      return false;
    const result = JSON.parse(value);
    return agent
      ? result?.sessionId === "" &&
          Object.keys(result).length === 2 &&
          typeof result.text === "string" &&
          !!result.text.trim()
      : result?.exitCode === 0 &&
          Object.keys(result).length === 3 &&
          typeof result.stdout === "string" &&
          typeof result.stderr === "string";
  }
  return (
    <details>
      <summary>{t("resolve")}</summary>
      <div className="stack compact">
        <small>{t("resolveHint")}</small>
        <label>
          {t("result")} (JSON, ≤ 64 KiB)
          <textarea
            className="code"
            rows={5}
            spellCheck={false}
            disabled={controls.pending}
            value={value}
            onChange={(e) => setValue(e.target.value)}
          />
        </label>
        <div>
          <Button
            variant={ButtonVariant.Secondary}
            disabled={controls.pending || !valid()}
            onClick={() =>
              controls.send(
                Action.RESOLVE,
                step.stepId,
                JSON.stringify(JSON.parse(value)),
              )
            }
          >
            {t("resolve")}
          </Button>
        </div>
      </div>
    </details>
  );
}
