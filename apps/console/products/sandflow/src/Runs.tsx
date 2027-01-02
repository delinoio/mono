// SPDX-License-Identifier: Apache-2.0
import { create, equals, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampDate, type Timestamp } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import {
  callUnaryMethod,
  createConnectQueryKey,
  createQueryOptions,
  useInfiniteQuery,
  useMutation as useConnectMutation,
  useQuery,
  useTransport,
} from "@connectrpc/connect-query";
import {
  Action,
  GetRunResponseSchema,
  type InterveneRequestSchema,
  Kind,
  RunSchema,
  Status,
  StepSchema,
  WorkflowService,
  type Attempt,
  type GetRunResponse,
  type Run,
  type Step,
  type Workflow,
} from "@delino/sandflow-protos/v1/sandflow_pb";
import {
  AlertDialog,
  AlertDialogActions,
  AlertDialogClose,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogTitle,
} from "delino-ui/alert-dialog";
import { Button, ButtonVariant } from "delino-ui/button";
import {
  type QueryClient,
  onlineManager,
  useMutation,
  useMutationState,
  useQueryClient,
} from "@tanstack/react-query";
import {
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import { type MessageKey, useI18n } from "./i18n.ts";
import {
  DateTime,
  isJson,
  More,
  pagination,
  Problem,
  useCompactViewport,
  useResume,
} from "./ui.tsx";

const methods = WorkflowService.method;
// The API limits JSON inputs and manual values to 64 KiB of UTF-8, not
// characters.
const jsonByteLimit = 64 * 1024;
// Match the engine's Go strings.TrimSpace check. JavaScript trim() keeps
// U+0085 NEXT LINE as nonblank and strips U+FEFF, which Go keeps.
const whitespaceOnly = /^\p{White_Space}*$/u;
const statuses: Record<Status, MessageKey> = {
  [Status.UNSPECIFIED]: "unknown",
  [Status.PAUSED]: "paused",
  [Status.CANCELLED]: "cancelled",
  [Status.RUNNING]: "running",
  [Status.SUCCEEDED]: "succeeded",
  [Status.WAITING]: "waiting",
};
const kinds: Record<Kind, MessageKey | { sdk: string }> = {
  [Kind.SANDBOX_PROVISION]: { sdk: "sand.provision" },
  [Kind.SANDBOX_EXEC]: { sdk: "sand.exec" },
  [Kind.SANDBOX_READ_FILE]: { sdk: "sand.readFile" },
  [Kind.SANDBOX_WRITE_FILE]: { sdk: "sand.writeFile" },
  [Kind.SANDBOX_SNAPSHOT]: { sdk: "sand.snapshot" },
  [Kind.SANDBOX_PAUSE]: { sdk: "sand.pause" },
  [Kind.SANDBOX_RESUME]: { sdk: "sand.resume" },
  [Kind.SANDBOX_RELEASE]: { sdk: "sand.release" },
  [Kind.DEVICES_LIST]: { sdk: "sand.devices" },
  [Kind.CREW_SEND]: { sdk: "crew.send" },
  [Kind.UNSPECIFIED]: "unknown",
  [Kind.AGENT]: "agent",
  [Kind.COMMAND]: "command",
  [Kind.MANAGER]: "manager",
  [Kind.EVENT]: "event",
  [Kind.APPROVAL]: "approval",
  [Kind.SLEEP]: "timer",
  [Kind.SCRIPT]: "script",
};

function exceedsJsonLimit(text: string) {
  return new TextEncoder().encode(text).length > jsonByteLimit;
}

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

function runQueryKey(runId: string, transport: Transport) {
  return createConnectQueryKey({
    schema: methods.getRun,
    input: { runId },
    cardinality: "finite",
    transport,
  });
}

// Shortest ID suffix of at least 8 characters that no other run shares, so
// that runs created in the same second stay distinct.
function runLabels(runIds: string[]): Map<string, string> {
  const labels = new Map<string, string>();
  for (const runId of runIds) {
    let length = Math.min(8, runId.length);
    while (
      length < runId.length &&
      runIds.some(
        (other) =>
          other !== runId && other.slice(-length) === runId.slice(-length),
      )
    ) {
      length += 1;
    }
    labels.set(runId, runId.slice(-length));
  }
  return labels;
}

// Native option text collapses consecutive spaces. Show repeated internal
// spaces in the event identifier as non-breaking spaces so the selected and
// listed option text keeps the stored spacing; the start request still sends
// the stored event name unchanged.
function displayedEventName(name: string) {
  return name.replace(/ {2,}/g, (spaces) => "\u00a0".repeat(spaces.length));
}

function formatRunOption(
  item: { status: Status; createdAt?: Timestamp },
  label: string,
  lang: string,
  t: (key: MessageKey) => string,
): string {
  // The closed narrow picker cuts the end of the option text, so show the
  // distinguishing run suffix before the localized status and creation time.
  const parts = [`…${label}`, t(statuses[item.status] ?? "unknown")];
  if (item.createdAt) {
    parts.push(
      timestampDate(item.createdAt).toLocaleString(lang, {
        dateStyle: "short",
        timeStyle: "short",
      }),
    );
  }
  return parts.join(" · ");
}

export function Runs({
  workflow,
  visible = true,
}: {
  workflow: Workflow;
  visible?: boolean;
}) {
  const { t, plural, lang } = useI18n();
  const pickerControl = useRef<HTMLSelectElement>(null);
  const historyControl = useRef<HTMLElement>(null);
  const selectorFocus = useRef<"picker" | "history" | null>(null);
  // The breakpoint replaces the history list and compact picker, so read the
  // active control before React removes it and restore the equivalent control
  // after the layout switch. Focus in any other control stays untouched.
  const compact = useCompactViewport(() => {
    const active = document.activeElement;
    if (active === pickerControl.current) {
      selectorFocus.current = "history";
    } else if (
      active instanceof HTMLButtonElement &&
      active.hasAttribute("title") &&
      active.parentElement === historyControl.current
    ) {
      selectorFocus.current = "picker";
    } else {
      selectorFocus.current = null;
    }
  });
  const previousCompact = useRef(compact);
  useLayoutEffect(() => {
    if (previousCompact.current === compact) return;
    previousCompact.current = compact;
    const target = selectorFocus.current;
    selectorFocus.current = null;
    const control =
      target === "picker"
        ? pickerControl.current
        : target === "history"
          ? (historyControl.current?.querySelector<HTMLButtonElement>(
              'button[aria-current="true"]',
            ) ?? null)
          : null;
    control?.focus({ preventScroll: true });
  }, [compact]);
  const { workflowId, eventName } = workflow;
  const [selected, select] = useState<string>();
  // A delayed start keeps a run that the owner selected after it began.
  const selectionVersion = useRef(0);
  const choose = (runId: string) => {
    selectionVersion.current += 1;
    select(runId);
  };
  const pickerStatusId = useId();
  const [availableRuns, setAvailableRuns] = useState<number | null>(null);
  const moreStart = useRef<number | null>(null);
  const client = useQueryClient();
  const transport = useTransport();
  const list = useInfiniteQuery(
    methods.listRuns,
    { workflowId, pageToken: "" },
    { ...pagination, refetchInterval: visible ? 8000 : false },
  );
  const cancelList = useCallback(
    () =>
      client.cancelQueries({
        queryKey: createConnectQueryKey({
          schema: methods.listRuns,
          input: { workflowId, pageToken: "" },
          pageParamKey: pagination.pageParamKey,
          cardinality: "infinite",
          transport,
        }),
        exact: true,
      }),
    [client, transport, workflowId],
  );
  useResume(visible, list.refetch, cancelList);
  const items = list.data?.pages.flatMap((page) => page.runs) ?? [];
  const runId = selected ?? items[0]?.runId;
  const summaryStatus = runId
    ? items.find((item) => item.runId === runId)?.status
    : undefined;
  // A scheduled start must not replace a run while the owner reviews it.
  useEffect(() => {
    if (runId && !selected) select(runId);
  }, [runId, selected]);
  const labels = runLabels([
    ...new Set([...items.map((item) => item.runId), ...(runId ? [runId] : [])]),
  ]);
  const label = (id: string) => labels.get(id) ?? id.slice(-8);
  const showPicker = compact && (items.length > 0 || Boolean(runId));
  const loadingMore = compact && list.isFetchingNextPage;
  // Loading a later run page from the compact picker appends options while the
  // picker stays closed. Announce the result, and after the last page removes
  // Load more, return focus to the picker if the removed button took it.
  useEffect(() => {
    const before = moreStart.current;
    if (!compact || before === null || list.isFetchingNextPage) return;
    moreStart.current = null;
    if (items.length <= before && list.hasNextPage) return;
    setAvailableRuns(items.length);
    if (!list.hasNextPage) {
      const active = document.activeElement;
      if (!active || active === document.body || !active.isConnected)
        focusIfAvailable(pickerControl.current);
    }
  }, [compact, items.length, list.hasNextPage, list.isFetchingNextPage]);
  return (
    <div className="stack">
      <div className={showPicker ? "runs-controls" : undefined}>
        <Start
          workflowId={workflowId}
          eventName={eventName}
          select={choose}
          selectionVersion={selectionVersion}
        />
        {showPicker && (
          <div className="run-picker row start">
            <label className="grow">
              {t("runs")}
              <select
                ref={pickerControl}
                aria-busy={loadingMore || undefined}
                aria-describedby={pickerStatusId}
                value={runId ?? ""}
                onChange={(e) => choose(e.target.value)}
              >
                {runId && !items.some((item) => item.runId === runId) && (
                  <option value={runId} title={runId}>
                    {label(runId)}
                  </option>
                )}
                {items.map((item) => (
                  <option
                    key={item.runId}
                    value={item.runId}
                    title={item.runId}
                  >
                    {formatRunOption(item, label(item.runId), lang, t)}
                  </option>
                ))}
              </select>
            </label>
            <More
              list={list}
              onMore={() => {
                moreStart.current = items.length;
              }}
            />
            <p
              id={pickerStatusId}
              className="dui-sr-only"
              role="status"
              aria-live="polite"
              aria-atomic="true"
            >
              {loadingMore
                ? t("loadingMoreRuns")
                : availableRuns !== null
                  ? plural("runsAvailable", availableRuns)
                  : null}
            </p>
          </div>
        )}
      </div>
      <Problem error={list.error} />
      <div className={compact ? "history compact" : "history"}>
        {!compact && (
          <aside className="choices" ref={historyControl}>
            {items.map((item) => (
              <button
                key={item.runId}
                type="button"
                title={item.runId}
                aria-current={runId === item.runId}
                onClick={() => choose(item.runId)}
              >
                <State value={item.status} />
                <small>
                  <DateTime value={item.createdAt} />
                </small>
                <code>{label(item.runId)}</code>
              </button>
            ))}
            <More list={list} />
          </aside>
        )}
        {runId ? (
          <Timeline
            key={runId}
            runId={runId}
            visible={visible}
            summaryStatus={summaryStatus}
          />
        ) : list.isPending ? (
          <p role="status">{t("loading")}</p>
        ) : (
          // A failed read has no result, so it is not an empty result.
          list.isSuccess && <p role="status">{t("noRuns")}</p>
        )}
      </div>
    </div>
  );
}

interface StartAttempt {
  input: string;
  eventName: string;
  id: string;
  error?: Error;
}

type TriggerChoice =
  { kind: "manual" } | { kind: "event"; eventName: string } | null;

// Switching workflows remounts the runs view. Keep the unresolved start
// request per query client and workflow so returning to the workflow reuses
// its request ID, shows its failure and blocks another start while pending.
const startAttempts = new WeakMap<QueryClient, Map<string, StartAttempt>>();

function startAttemptsOf(client: QueryClient) {
  let attempts = startAttempts.get(client);
  if (!attempts) {
    attempts = new Map();
    startAttempts.set(client, attempts);
  }
  return attempts;
}

function usePendingRequest(mutationKey: readonly string[]) {
  const requests = useMutationState({
    filters: { mutationKey, exact: true, status: "pending" },
    select: (mutation) => mutation.state.isPaused,
  });
  return { pending: requests.length > 0, queued: requests.includes(true) };
}

function Start({
  workflowId,
  eventName,
  select,
  selectionVersion,
}: {
  workflowId: string;
  eventName: string;
  select(id: string): void;
  selectionVersion: { current: number };
}) {
  const { t } = useI18n();
  const transport = useTransport();
  const client = useQueryClient();
  const startKey = ["startRun", workflowId] as const;
  // Another mount can hold the pending start after a workflow switch, so the
  // shared mutation cache carries the lock.
  const shared = usePendingRequest(startKey);
  // The confirmed run is selected from the response. A hidden view's refresh
  // must not hold the start pending.
  const start = useConnectMutation(methods.startRun, {
    mutationKey: startKey,
    onSuccess: async ({ run }, variables) => {
      const id = variables.workflowId ?? workflowId;
      const attempts = startAttemptsOf(client);
      const attempt = attempts.get(id);
      if (attempt && attempt.id === variables.requestId) attempts.delete(id);
      // A retry can return a completed run. Cancel older reads before
      // caching its history so a failed refresh leaves the result visible.
      await client.cancelQueries();
      if (run && terminal(run.status))
        client.setQueryData(
          runQueryKey(run.runId, transport),
          create(GetRunResponseSchema, { run }),
        );
      void client.invalidateQueries();
    },
    onError: (error, variables) => {
      const id = variables.workflowId ?? workflowId;
      const attempts = startAttemptsOf(client);
      const attempt = attempts.get(id);
      if (attempt && attempt.id === variables.requestId)
        attempts.set(id, { ...attempt, error });
    },
  });
  const pending = start.isPending || shared.pending;
  // Keep the event name that the owner chose, not only the choice. The
  // workflow can change while this form stays mounted, and a choice must not
  // move to another trigger. When the chosen event changes or disappears,
  // require an explicit new choice before starting the kept input.
  const [choice, setChoice] = useState<TriggerChoice>({ kind: "manual" });
  const staleEvent = choice?.kind === "event" && choice.eventName !== eventName;
  if (staleEvent) setChoice(null);
  const currentChoice = staleEvent ? null : choice;
  const event = currentChoice?.kind === "event";
  const name = event ? eventName : "";
  const [input, setInput] = useState("{}");
  const inputErrorId = useId();
  const tooLarge = exceedsJsonLimit(input);
  const valid = !tooLarge && isJson(input);
  const attempt = startAttempts.get(client)?.get(workflowId);
  // A failed delivery belongs to its trigger. Choosing another trigger does
  // not show the earlier failure as that new start's failure.
  const failure =
    currentChoice === null
      ? attempt?.error
      : attempt?.eventName === name
        ? (attempt?.error ?? start.error)
        : undefined;
  return (
    <form
      className="stack compact start-form"
      onSubmit={(e) => {
        e.preventDefault();
        if (
          pending ||
          client.isMutating({ mutationKey: startKey, exact: true }) > 0 ||
          !valid ||
          currentChoice === null
        )
          return;
        const attempts = startAttemptsOf(client);
        // A response lost after commit must resolve to the original run.
        // Rotate only after acknowledgement or a change to the submitted
        // parameters.
        const previous = attempts.get(workflowId);
        const id =
          previous?.input === input && previous.eventName === name
            ? previous.id
            : requestId();
        attempts.set(workflowId, { input, eventName: name, id });
        const startedSelection = selectionVersion.current;
        start.mutate(
          {
            workflowId,
            inputJson: input,
            eventName: name,
            requestId: id,
          },
          {
            onSuccess: ({ run }) => {
              if (run) {
                // A delayed start must not replace a run that the owner
                // selected after it began.
                if (selectionVersion.current === startedSelection)
                  select(run.runId);
              }
            },
          },
        );
      }}
    >
      <div className="row start">
        {(eventName || currentChoice === null) && (
          <label>
            {t("triggers")}
            <select
              disabled={pending}
              value={currentChoice === null ? "" : event ? "event" : "manual"}
              onChange={(e) => {
                if (e.target.value === "manual") setChoice({ kind: "manual" });
                else if (e.target.value === "event" && eventName)
                  setChoice({ kind: "event", eventName });
                else setChoice(null);
              }}
            >
              {currentChoice === null && (
                <option value="">{t("select")}</option>
              )}
              <option value="manual">{t("manual")}</option>
              {eventName && (
                <option value="event">
                  {t("eventOption", {
                    name: displayedEventName(eventName),
                  })}
                </option>
              )}
            </select>
          </label>
        )}
        <label className="grow">
          {t("runInput")}
          <input
            className="code"
            disabled={pending}
            value={input}
            onChange={(e) => setInput(e.target.value)}
            aria-invalid={!valid}
            aria-describedby={!valid ? inputErrorId : undefined}
          />
        </label>
        <Button
          type="submit"
          disabled={pending || !valid || currentChoice === null}
        >
          {t("start")}
        </Button>
      </div>
      {!valid && (
        <small id={inputErrorId} className="field-error" role="status">
          {t(tooLarge ? "inputTooLarge" : "invalidJson")}
        </small>
      )}
      {shared.queued && <p role="status">{t("requestQueued")}</p>}
      <Problem error={failure ?? null} />
    </form>
  );
}

interface StaleRun {
  data: GetRunResponse | undefined;
  count: number;
}

interface StaleRuns {
  markers: Map<string, StaleRun>;
  listeners: Set<() => void>;
}

// A rejected step decision leaves the cached run stale. Keep the read marker
// per query client and run so returning to the run keeps its action controls
// locked until a newer read arrives. Markers are a small external store so a
// successful read can clear the lock even when the cached data object stays
// the same.
const staleRuns = new WeakMap<QueryClient, StaleRuns>();

function staleRunsOf(client: QueryClient) {
  let runs = staleRuns.get(client);
  if (!runs) {
    runs = { markers: new Map(), listeners: new Set() };
    staleRuns.set(client, runs);
  }
  return runs;
}

function publishStaleRuns(runs: StaleRuns) {
  for (const listener of [...runs.listeners]) listener();
}

function markStaleRun(client: QueryClient, runId: string, marker: StaleRun) {
  const runs = staleRunsOf(client);
  runs.markers.set(runId, marker);
  publishStaleRuns(runs);
}

function clearStaleRun(client: QueryClient, runId: string, marker: StaleRun) {
  const runs = staleRuns.get(client);
  if (!runs || runs.markers.get(runId) !== marker) return;
  runs.markers.delete(runId);
  publishStaleRuns(runs);
}

function runReadIsFresh(
  state:
    { data: GetRunResponse | undefined; dataUpdateCount: number } | undefined,
  marker: StaleRun,
) {
  return (
    state !== undefined &&
    (state.data !== marker.data || state.dataUpdateCount > marker.count)
  );
}

function useStaleRun(client: QueryClient, runId: string) {
  const subscribe = useCallback(
    (listener: () => void) => {
      const runs = staleRunsOf(client);
      runs.listeners.add(listener);
      return () => {
        runs.listeners.delete(listener);
      };
    },
    [client],
  );
  const snapshot = useCallback(
    () => staleRuns.get(client)?.markers.get(runId),
    [client, runId],
  );
  return useSyncExternalStore(subscribe, snapshot);
}

interface ActionFailures {
  errors: Map<string, Error>;
  listeners: Set<() => void>;
}

// A failed action stays reported on its run when the timeline unmounts during
// a workflow, view or run change.
const actionFailures = new WeakMap<QueryClient, ActionFailures>();

function actionFailuresOf(client: QueryClient) {
  let failures = actionFailures.get(client);
  if (!failures) {
    failures = { errors: new Map(), listeners: new Set() };
    actionFailures.set(client, failures);
  }
  return failures;
}

function publishActionFailures(failures: ActionFailures) {
  for (const listener of [...failures.listeners]) listener();
}

function reportActionFailure(client: QueryClient, runId: string, error: Error) {
  const failures = actionFailuresOf(client);
  if (failures.errors.get(runId) === error) return;
  failures.errors.set(runId, error);
  publishActionFailures(failures);
}

function clearActionFailure(client: QueryClient, runId: string) {
  const failures = actionFailures.get(client);
  if (!failures || !failures.errors.has(runId)) return;
  failures.errors.delete(runId);
  publishActionFailures(failures);
}

function useActionFailure(client: QueryClient, runId: string) {
  const subscribe = useCallback(
    (listener: () => void) => {
      const failures = actionFailuresOf(client);
      failures.listeners.add(listener);
      return () => {
        failures.listeners.delete(listener);
      };
    },
    [client],
  );
  const snapshot = useCallback(
    () => actionFailures.get(client)?.errors.get(runId),
    [client, runId],
  );
  return useSyncExternalStore(subscribe, snapshot);
}

function requestId() {
  const ms = Date.now().toString(16).padStart(12, "0");
  const random = crypto.randomUUID();
  return ms.slice(0, 8) + "-" + ms.slice(8) + "-7" + random.slice(15);
}

type Send = (
  action: Action,
  stepId?: string,
  valueJson?: string,
  trigger?: HTMLElement | null,
) => void;

function visibleInDisclosures(element: HTMLElement) {
  let node: HTMLElement = element;
  while (node.parentElement) {
    const parent = node.parentElement;
    if (
      parent instanceof HTMLDetailsElement &&
      !parent.open &&
      node.tagName !== "SUMMARY"
    )
      return false;
    node = parent;
  }
  return true;
}

function focusIfAvailable(element: HTMLElement | null) {
  if (!element) return false;
  element.focus({ preventScroll: true });
  if (document.activeElement !== element) return false;
  element.scrollIntoView({ block: "nearest" });
  return true;
}

function holdsFocus(element: Element | null) {
  return (
    element !== null &&
    element !== document.body &&
    element !== document.documentElement &&
    element.isConnected
  );
}

interface FocusedStepControl {
  control: HTMLElement;
  stepId: string;
}

// A background poll can remove a focused step control, for example the event
// input when another client delivers the event and the step closes. The
// browser then leaves focus on the page body. When no other element takes
// focus in that commit, focus the surviving step summary.
function useRemovedStepControlFocus(
  timeline: { current: HTMLElement | null },
  summaries: { current: Map<string, HTMLElement> },
) {
  const focused = useRef<FocusedStepControl | null>(null);
  useLayoutEffect(() => {
    const onFocusIn = (event: FocusEvent) => {
      const target = event.target;
      const section = timeline.current;
      if (!(target instanceof HTMLElement) || !section?.contains(target)) {
        focused.current = null;
        return;
      }
      const article = target.closest<HTMLElement>("article.step[data-step-id]");
      const stepId = article?.dataset.stepId;
      focused.current = article && stepId ? { control: target, stepId } : null;
    };
    document.addEventListener("focusin", onFocusIn);
    return () => {
      document.removeEventListener("focusin", onFocusIn);
      focused.current = null;
    };
  }, [timeline]);
  useLayoutEffect(() => {
    const current = focused.current;
    if (current === null) return;
    const active = document.activeElement;
    if (current.control.isConnected) {
      if (active === current.control) return;
      if (holdsFocus(active)) {
        focused.current = null;
        return;
      }
      // A pending action disables its control and drops focus to the page
      // body before the action effect restores it. Release the record after
      // that effect had its turn when focus really left the control.
      queueMicrotask(() => {
        if (
          focused.current === current &&
          document.activeElement !== current.control
        )
          focused.current = null;
      });
      return;
    }
    focused.current = null;
    if (holdsFocus(active)) return;
    const summary = summaries.current.get(current.stepId) ?? null;
    if (summary?.isConnected && visibleInDisclosures(summary))
      focusIfAvailable(summary);
  });
}

interface Controls {
  organizationId: string;
  send: Send;
  pending: boolean;
  stale: boolean;
  status: Status;
  live: boolean;
  registerSummary(stepId: string, summary: HTMLElement | null): void;
}

function stepAlertKey(step: Step) {
  return `step:${step.stepId}`;
}

function attemptAlertKey(step: Step, index: number) {
  return `attempt:${step.stepId}:${index}`;
}

// A failure can appear on the run, its step and its latest attempt with the
// same message. Only a paused run or step has a current failure to announce,
// and its first occurrence claims the single live alert. Earlier attempts and
// resolved failures stay in the history as context without an alert role.
function alertOwners(run: Run) {
  const seen = new Set<string>();
  const owners = new Set<string>();
  if (terminal(run.status)) return owners;
  const claim = (key: string, error: string) => {
    if (!error || seen.has(error)) return;
    seen.add(error);
    owners.add(key);
  };
  if (run.status === Status.PAUSED) claim("run", run.error);
  const visit = (node: Branch) => {
    const { step } = node;
    if (step.status === Status.PAUSED) {
      claim(stepAlertKey(step), step.error);
      const latest = step.attempts.length - 1;
      if (latest >= 0)
        claim(attemptAlertKey(step, latest), step.attempts[latest].error);
    }
    node.children.forEach(visit);
  };
  for (const node of stepTree(run.steps)) visit(node);
  return owners;
}

function Failure({ error, announce }: { error?: string; announce: boolean }) {
  if (!error) return null;
  return announce ? (
    <p role="alert">{error}</p>
  ) : (
    <p className="field-error">{error}</p>
  );
}

interface Decision {
  request: MessageInitShape<typeof InterveneRequestSchema>;
  reviewed?: Run;
}

function decisionStillApplies(reviewed: Run, current: Run, stepId?: string) {
  if (reviewed.runId !== current.runId || reviewed.status !== current.status)
    return false;
  // Cancellation applies to the whole run. Other decisions depend only on
  // the reviewed step, including its payload and the complete attempt history.
  if (!stepId) return equals(RunSchema, reviewed, current);
  const before = reviewed.steps.find((step) => step.stepId === stepId);
  const after = current.steps.find((step) => step.stepId === stepId);
  return !!before && !!after && equals(StepSchema, before, after);
}

export function Timeline({
  runId,
  visible = true,
  summaryStatus,
}: {
  runId: string;
  visible?: boolean;
  summaryStatus?: Status;
}) {
  const { t } = useI18n();
  const [confirmCancel, setConfirmCancel] = useState(false);
  const client = useQueryClient();
  const transport = useTransport();
  const cancelButton = useRef<HTMLButtonElement>(null);
  const timelineSection = useRef<HTMLElement>(null);
  const timelineTitleId = useId();
  const [runAnnouncement, setRunAnnouncement] = useState<{
    id: number;
    text: string;
  } | null>(null);
  const announcedRun = useRef<{
    status: Status;
    approvals: Set<string>;
  } | null>(null);
  const query = useQuery(
    methods.getRun,
    { runId },
    {
      refetchInterval: (query) =>
        !visible || terminal(query.state.data?.run?.status) ? false : 2500,
    },
  );
  const runKey = useMemo(
    () => runQueryKey(runId, transport),
    [runId, transport],
  );
  const cancelRun = useCallback(
    () => client.cancelQueries({ queryKey: runKey, exact: true }),
    [client, runKey],
  );
  useResume(visible, query.refetch, cancelRun);
  // The selected list entry can report that the run ended before its detail
  // read returns. Mark the cached timeline stale and request a fresh read;
  // intervention controls stay disabled while that cached status is active.
  const summaryEnded = terminal(summaryStatus);
  const cachedStatus = query.data?.run?.status;
  const markedStale = useRef(false);
  useEffect(() => {
    if (!summaryEnded || !cachedStatus || terminal(cachedStatus)) return;
    if (markedStale.current) return;
    markedStale.current = true;
    void client.invalidateQueries({
      queryKey: runKey,
      exact: true,
      refetchType:
        visible && query.fetchStatus !== "fetching" ? "active" : "none",
    });
  }, [summaryEnded, cachedStatus, visible, query.fetchStatus, client, runKey]);
  // Keep a pending action locked when the run unmounts during another
  // selection and mounts again before the request settles.
  const pendingKey = ["intervene", runId] as const;
  const shared = usePendingRequest(pendingKey);
  const storedActionFailure = useActionFailure(client, runId);
  const requireRunRead = () => {
    const state = client.getQueryState(runKey);
    markStaleRun(client, runId, {
      data: state?.data,
      count: state?.dataUpdateCount ?? 0,
    });
  };
  const action = useMutation({
    mutationKey: pendingKey,
    mutationFn: async ({ request, reviewed }: Decision) => {
      if (reviewed) {
        // React Query resumes paused mutations before reconnect refetches.
        // Discard any earlier poll and bypass the console's fresh cache.
        await cancelRun();
        requireRunRead();
        const { run } = await client.fetchQuery({
          ...createQueryOptions(methods.getRun, { runId }, { transport }),
          staleTime: 0,
        });
        if (!run || !decisionStillApplies(reviewed, run, request.stepId))
          throw new Error(t("decisionChanged"));
      }
      return callUnaryMethod(transport, methods.intervene, request);
    },
    onSuccess: async ({ run }) => {
      clearActionFailure(client, runId);
      // Show the run that the server acknowledged even if the following read
      // fails, so a cancelled run does not keep its actions.
      await client.cancelQueries();
      if (run)
        client.setQueryData<GetRunResponse>(
          runKey,
          (data) => data && { ...data, run },
        );
      await client.invalidateQueries();
    },
    onError: (error, variables) => {
      reportActionFailure(client, variables.request.runId ?? runId, error);
      if (
        !(error instanceof ConnectError) ||
        error.code !== Code.FailedPrecondition
      )
        return;
      // A step-state conflict means the cached run is stale. Read the run
      // again, and keep the action controls locked until that read succeeds.
      requireRunRead();
      void (async () => {
        await client.cancelQueries({ queryKey: runKey, exact: true });
        await client.invalidateQueries({
          queryKey: runKey,
          exact: true,
          refetchType: "all",
        });
      })();
    },
  });
  const actionError = action.error ?? storedActionFailure ?? null;
  const staleMarker = useStaleRun(client, runId);
  const decisionStale =
    staleMarker !== undefined &&
    !runReadIsFresh(client.getQueryState(runKey), staleMarker);
  useEffect(() => {
    if (staleMarker === undefined) return;
    if (!decisionStale) {
      clearStaleRun(client, runId, staleMarker);
      return;
    }
    // The query observer keeps unchanged data references, so watch the query
    // cache for a successful read that releases the stale lock.
    const check = () => {
      if (runReadIsFresh(client.getQueryState(runKey), staleMarker))
        clearStaleRun(client, runId, staleMarker);
    };
    check();
    return client.getQueryCache().subscribe(check);
  }, [client, runId, runKey, decisionStale, staleMarker]);
  const stepSummaries = useRef(new Map<string, HTMLElement>());
  const registerSummary = useCallback(
    (stepId: string, summary: HTMLElement | null) => {
      if (summary) stepSummaries.current.set(stepId, summary);
      else stepSummaries.current.delete(stepId);
    },
    [],
  );
  useRemovedStepControlFocus(timelineSection, stepSummaries);
  const actionFocus = useRef<{
    stepId: string;
    trigger: HTMLElement | null;
  } | null>(null);
  const actionErrorArea = useRef<HTMLDivElement>(null);
  const revealedActionError = useRef<Error>(null);
  const mutationPending = action.isPending || shared.pending;
  const pending = mutationPending || decisionStale;
  // A pending action disables its control, so the browser drops focus to the
  // body. On failure, return focus to that control; when a successful action
  // removes its controls, move focus to the completed step summary. A failed
  // cancellation without a step keeps focusing the error and scrolling it
  // into view. The stale decision lock keeps the controls disabled, but a
  // settled action still recovers focus to an enabled fallback.
  useEffect(() => {
    if (!visible || mutationPending) return;
    const target = actionFocus.current;
    if (target && (actionError || action.status === "success")) {
      const trigger = target.trigger;
      const control =
        trigger?.isConnected &&
        !(trigger instanceof HTMLButtonElement && trigger.disabled) &&
        visibleInDisclosures(trigger)
          ? trigger
          : null;
      const summary = stepSummaries.current.get(target.stepId) ?? null;
      const focused =
        focusIfAvailable(control) ||
        focusIfAvailable(
          summary?.isConnected && visibleInDisclosures(summary)
            ? summary
            : null,
        ) ||
        (!actionError && focusIfAvailable(timelineSection.current));
      if (focused) {
        actionFocus.current = null;
        if (actionError) revealedActionError.current = actionError;
        return;
      }
    }
    if (
      !actionError ||
      revealedActionError.current === actionError ||
      !actionErrorArea.current
    )
      return;
    actionFocus.current = null;
    revealedActionError.current = actionError;
    actionErrorArea.current.focus({ preventScroll: true });
    actionErrorArea.current.scrollIntoView({ block: "nearest" });
  }, [visible, mutationPending, actionError, action.status]);
  const run = query.data?.run;
  // A poll that changes the run status or adds a waiting approval updates a
  // persistent polite status region, so assistive technology announces the
  // transition while focus and any text entry stay where the owner left them.
  // The first read records the starting state without announcing it.
  useEffect(() => {
    if (!run) return;
    const active = !terminal(run.status);
    const approvals = new Set(
      run.steps
        .filter(
          (step) =>
            active &&
            step.kind === Kind.APPROVAL &&
            step.status === Status.WAITING,
        )
        .map((step) => step.stepId),
    );
    const previous = announcedRun.current;
    announcedRun.current = { status: run.status, approvals };
    if (previous === null) return;
    const updates: string[] = [];
    if (previous.status !== run.status)
      updates.push(
        t("runStatusChanged", {
          status: t(statuses[run.status] ?? "unknown"),
        }),
      );
    for (const step of run.steps) {
      if (
        step.kind !== Kind.APPROVAL ||
        step.status !== Status.WAITING ||
        !active ||
        previous.approvals.has(step.stepId)
      )
        continue;
      updates.push(
        t("approvalNeeded", {
          step: step.name || t("approval"),
        }),
      );
    }
    if (updates.length === 0) return;
    setRunAnnouncement((current) => ({
      id: (current?.id ?? 0) + 1,
      text: updates.join(" "),
    }));
  }, [run, t]);
  if (!run)
    return query.isPending ? (
      <p role="status">{t("loading")}</p>
    ) : (
      <Problem error={query.error} />
    );
  const stale = summaryEnded && !terminal(run.status);
  const send: Send = (actionType, stepId, valueJson, trigger) => {
    if (
      !pending &&
      !stale &&
      client.isMutating({ mutationKey: pendingKey, exact: true }) === 0
    ) {
      actionFocus.current = stepId
        ? { stepId, trigger: trigger ?? null }
        : null;
      clearActionFailure(client, runId);
      action.mutate({
        request: { runId, action: actionType, stepId, valueJson },
        reviewed: onlineManager.isOnline() ? undefined : run,
      });
    }
  };
  const controls = {
    organizationId: run.organizationId,
    send,
    pending,
    stale,
    status: run.status,
    live: visible && !terminal(run.status) && !stale,
    registerSummary,
  };
  const alerts = alertOwners(run);
  return (
    <section
      ref={timelineSection}
      className="stack timeline"
      tabIndex={-1}
      aria-labelledby={timelineTitleId}
    >
      {/* Keep the status region mounted across polls so its updates reach
          assistive technology without moving focus or interrupting entry. */}
      <p
        className="dui-sr-only"
        role="status"
        aria-live="polite"
        aria-atomic="true"
      >
        {runAnnouncement === null ? null : (
          <span key={runAnnouncement.id}>{runAnnouncement.text}</span>
        )}
      </p>
      <div className="row spread">
        <h2 id={timelineTitleId}>{t("timeline")}</h2>
        <State value={run.status} />
        {!terminal(run.status) && (
          <Button
            ref={cancelButton}
            variant={ButtonVariant.Secondary}
            disabled={pending || stale}
            onClick={() => setConfirmCancel(true)}
          >
            {t("cancel")}
          </Button>
        )}
      </div>
      <AlertDialog
        open={confirmCancel && !terminal(run.status) && !stale}
        onOpenChange={(next) => {
          if (!next) setConfirmCancel(false);
        }}
      >
        <AlertDialogContent
          finalFocus={() => {
            const trigger = cancelButton.current;
            if (trigger?.isConnected && !trigger.disabled) return trigger;
            return timelineSection.current;
          }}
        >
          <AlertDialogTitle>{t("cancel")}</AlertDialogTitle>
          <AlertDialogDescription>
            {t("cancelConfirm")} <code>{run.runId}</code>
          </AlertDialogDescription>
          <AlertDialogActions>
            <AlertDialogClose variant={ButtonVariant.Secondary}>
              {t("close")}
            </AlertDialogClose>
            <AlertDialogClose
              value="confirm"
              variant={ButtonVariant.Danger}
              disabled={pending || stale}
              action={() => {
                send(Action.CANCEL);
                setConfirmCancel(false);
              }}
            >
              {t("cancel")}
            </AlertDialogClose>
          </AlertDialogActions>
        </AlertDialogContent>
      </AlertDialog>
      <small>
        <code>{run.runId}</code> · <DateTime value={run.createdAt} />
      </small>
      {shared.queued && <p role="status">{t("requestQueued")}</p>}
      {(query.error || actionError) && (
        <div ref={actionErrorArea} tabIndex={-1}>
          <Problem error={query.error} />
          {actionError !== query.error && <Problem error={actionError} />}
        </div>
      )}
      <Failure error={run.error} announce={alerts.has("run")} />
      <Steps steps={run.steps} controls={controls} alerts={alerts} />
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

function stepTree(steps: Step[]) {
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

function Steps({
  steps,
  controls,
  alerts,
}: {
  steps: Step[];
  controls: Controls;
  alerts: Set<string>;
}) {
  return (
    <Branches nodes={stepTree(steps)} controls={controls} alerts={alerts} />
  );
}

function Branches({
  nodes,
  controls,
  alerts,
}: {
  nodes: Branch[];
  controls: Controls;
  alerts: Set<string>;
}) {
  const { t } = useI18n();
  const groups: Branch[][] = [];
  const byGroup = new Map<string, Branch[]>();
  for (const node of nodes) {
    const { groupId } = node.step;
    if (groupId) {
      const existing = byGroup.get(groupId);
      if (existing) {
        existing.push(node);
        continue;
      }
      const group = [node];
      byGroup.set(groupId, group);
      groups.push(group);
    } else {
      groups.push([node]);
    }
  }
  return (
    <ol className="steps">
      {groups.map((group) => {
        const first = group[0].step;
        const content = group.map((node) => (
          <StepItem
            key={node.step.stepId}
            node={node}
            controls={controls}
            alerts={alerts}
          />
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

function StepItem({
  node,
  controls,
  alerts,
}: {
  node: Branch;
  controls: Controls;
  alerts: Set<string>;
}) {
  const { t, lang } = useI18n();
  const { step, index, children } = node;
  const kind = kinds[step.kind] ?? "unknown";
  const { send, pending, stale, status, registerSummary } = controls;
  const registerStepSummary = useCallback(
    (element: HTMLElement | null) => {
      registerSummary(step.stepId, element);
    },
    [registerSummary, step.stepId],
  );
  const [input, setInput] = useState("");
  const summaryId = useId();
  const payloadId = useId();
  const approveLabelId = useId();
  const rejectLabelId = useId();
  const retryLabelId = useId();
  const inputErrorId = useId();
  const eventLabelId = useId();
  const waiting = step.status === Status.WAITING && !terminal(status);
  const tooLarge = exceedsJsonLimit(input);
  const valid = !tooLarge && isJson(input);
  const invalidInput = Boolean(input) && !valid;
  return (
    <article
      className="step"
      aria-labelledby={summaryId}
      data-step-id={step.stepId}
    >
      <details open={waiting || step.status === Status.PAUSED}>
        <summary id={summaryId} ref={registerStepSummary}>
          <span className="number">{index.toLocaleString(lang)}</span>
          <strong>{step.name}</strong>{" "}
          <small>{typeof kind === "string" ? t(kind) : kind.sdk}</small>{" "}
          <State value={step.status} />
        </summary>
        <div className="stack compact">
          {step.payloadJson && (
            <Output id={payloadId} json={step.payloadJson} />
          )}
          <Failure
            error={step.error}
            announce={alerts.has(stepAlertKey(step))}
          />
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
              summaryId={summaryId}
              organizationId={controls.organizationId}
              announce={alerts.has(attemptAlertKey(step, i))}
              live={controls.live}
            />
          ))}
          {step.resultJson && <Output json={step.resultJson} />}
          {waiting && step.kind === Kind.APPROVAL && (
            <div className="row">
              <Button
                aria-labelledby={`${approveLabelId} ${summaryId}`}
                aria-describedby={step.payloadJson ? payloadId : undefined}
                disabled={pending || stale}
                onClick={(e) =>
                  send(Action.APPROVE, step.stepId, undefined, e.currentTarget)
                }
              >
                <span id={approveLabelId}>{t("approve")}</span>
              </Button>
              <Button
                aria-labelledby={`${rejectLabelId} ${summaryId}`}
                aria-describedby={step.payloadJson ? payloadId : undefined}
                variant={ButtonVariant.Secondary}
                disabled={pending || stale}
                onClick={(e) =>
                  send(Action.REJECT, step.stepId, undefined, e.currentTarget)
                }
              >
                <span id={rejectLabelId}>{t("reject")}</span>
              </Button>
            </div>
          )}
          {/* A pending delivery carries the submitted JSON and a successful
              reply removes this form, so keep the field read-only until the
              request settles. */}
          {waiting && step.kind === Kind.EVENT && (
            <div className="stack compact">
              <div className="row start">
                <label className="grow">
                  <span id={eventLabelId}>{t("eventInput")}</span>
                  <input
                    className="code"
                    readOnly={pending}
                    aria-labelledby={`${eventLabelId} ${summaryId}`}
                    value={input}
                    aria-invalid={invalidInput}
                    aria-describedby={invalidInput ? inputErrorId : undefined}
                    onChange={(e) => {
                      if (!pending) setInput(e.target.value);
                    }}
                  />
                </label>
                <Button
                  disabled={pending || stale || !valid}
                  onClick={(e) =>
                    send(Action.EVENT, step.stepId, input, e.currentTarget)
                  }
                >
                  {t("send")}
                </Button>
              </div>
              {invalidInput && (
                <small id={inputErrorId} className="field-error" role="status">
                  {t(tooLarge ? "eventInputTooLarge" : "invalidJson")}
                </small>
              )}
            </div>
          )}
          {step.status === Status.PAUSED && status === Status.PAUSED && (
            <>
              <div>
                <Button
                  aria-labelledby={`${retryLabelId} ${summaryId}`}
                  aria-describedby={step.payloadJson ? payloadId : undefined}
                  disabled={pending || stale}
                  onClick={(e) =>
                    send(Action.RETRY, step.stepId, undefined, e.currentTarget)
                  }
                >
                  <span id={retryLabelId}>{t("retry")}</span>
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
          <Branches nodes={children} controls={controls} alerts={alerts} />
        </details>
      )}
    </article>
  );
}

// An unchanged poll keeps the same data reference, so the run view does not
// render again. An open attempt reads the time from a local clock while the
// run is active and the view is visible.
const clockTickMs = 1000;

function useClock(active: boolean): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!active) return;
    const update = () => setNow(Date.now());
    update();
    const timer = window.setInterval(update, clockTickMs);
    return () => window.clearInterval(timer);
  }, [active]);
  return now;
}

function AttemptRow({
  step,
  attempt,
  index,
  summaryId,
  organizationId,
  announce,
  live,
}: {
  step: Step;
  attempt: Attempt;
  index: number;
  summaryId: string;
  organizationId: string;
  announce: boolean;
  live: boolean;
}) {
  const { t, lang } = useI18n();
  const conversationLabelId = useId();
  const attemptLabelId = useId();
  const startedAt = attempt.startedAt
    ? timestampDate(attempt.startedAt).valueOf()
    : undefined;
  const endedAt = attempt.endedAt
    ? timestampDate(attempt.endedAt).valueOf()
    : undefined;
  const open = live && startedAt !== undefined && endedAt === undefined;
  const now = useClock(open);
  const duration =
    startedAt === undefined
      ? undefined
      : (endedAt ?? (open ? now : Date.now())) - startedAt;
  const chat =
    step.kind === Kind.AGENT ||
    step.kind === Kind.MANAGER ||
    step.kind === Kind.CREW_SEND;
  return (
    <div className="attempt">
      <small>
        <span id={attemptLabelId}>
          {t("attempt")} {index.toLocaleString(lang)}
        </span>{" "}
        {attempt.manual && t("suppliedResult")} ·{" "}
        <DateTime value={attempt.startedAt} />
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
        (chat && organizationId ? (
          <a
            href={
              "/orgs/" +
              encodeURIComponent(organizationId) +
              "/sandcrew/sessions/" +
              encodeURIComponent(attempt.sessionId)
            }
            aria-labelledby={`${conversationLabelId} ${summaryId} ${attemptLabelId}`}
            target="_blank"
            rel="noreferrer"
          >
            <span id={conversationLabelId}>{t("conversation")}</span> ↗
          </a>
        ) : (
          <code>{attempt.sessionId}</code>
        ))}
      <Failure error={attempt.error} announce={announce} />
      {attempt.outputJson &&
        (attempt.error || attempt.outputJson !== step.resultJson) && (
          <Output json={attempt.outputJson} />
        )}
    </div>
  );
}

function hasOnlyKeys<K extends string>(
  value: object,
  keys: readonly K[],
): value is Record<K, unknown> {
  const own = Object.keys(value);
  return own.length === keys.length && keys.every((key) => key in value);
}

function Output({ json, id }: { json: string; id?: string }) {
  let value: unknown;
  try {
    value = JSON.parse(json);
  } catch {
    return <pre id={id}>{json}</pre>;
  }
  // The compact views show only the fields of their shape. Any other key
  // would be hidden from the owner, so such a value falls through to the
  // full JSON view.
  if (
    typeof value === "object" &&
    value !== null &&
    hasOnlyKeys(value, ["stdout", "stderr", "exitCode"]) &&
    typeof value.stdout === "string" &&
    typeof value.stderr === "string"
  ) {
    // Keep the stored token so the compact view does not normalize a number
    // such as 1.0 or -0.
    const exitCode = compactExitCode(
      value.exitCode,
      rawTopLevelValue(json, "exitCode"),
    );
    if (exitCode !== undefined) {
      return (
        <pre id={id}>
          <code>exitCode {exitCode}</code>
          {"\nstdout\n"}
          {value.stdout}
          {"\nstderr\n"}
          {value.stderr}
        </pre>
      );
    }
  }
  if (
    typeof value === "object" &&
    value !== null &&
    hasOnlyKeys(value, ["sessionId", "text"]) &&
    typeof value.sessionId === "string" &&
    typeof value.text === "string"
  ) {
    return <pre id={id}>{value.text}</pre>;
  }
  // Print the stored JSON, not a re-serialized value. A JavaScript number
  // rounds an integer above 2^53, which would hide the identifier that the
  // service stored, and a JSON string keeps its quotes, so it stays distinct
  // from null, booleans and numbers.
  return <pre id={id}>{formatJson(json)}</pre>;
}

// A compact command result prints the stored exitCode token verbatim, so an
// integer above 2^53 keeps every digit. Safe integers keep their stored token
// too, such as 1.0 and -0, while plain integer tokens beyond that range stay
// compact instead of rounding.
function compactExitCode(value: unknown, token: string | undefined) {
  if (typeof value !== "number") return undefined;
  if (!Number.isFinite(value) || !Number.isInteger(value)) return undefined;
  if (!Number.isSafeInteger(value) && !/^-?(?:0|[1-9]\d*)$/.test(token ?? "")) {
    return undefined;
  }
  return token ?? String(value);
}

// Indents valid JSON text like JSON.stringify(value, null, 2) while it copies
// every token as stored, so a number keeps all of its digits.
export function formatJson(text: string) {
  const space = (depth: number) => "  ".repeat(depth);
  let out = "";
  let depth = 0;
  let inString = false;
  for (let i = 0; i < text.length; i++) {
    const char = text[i];
    if (inString) {
      out += char;
      if (char === "\\") out += text[++i] ?? "";
      else if (char === '"') inString = false;
      continue;
    }
    switch (char) {
      case '"':
        inString = true;
        out += char;
        break;
      case "{":
      case "[": {
        let next = i + 1;
        while (/\s/.test(text[next] ?? "")) next++;
        if (text[next] === (char === "{" ? "}" : "]")) {
          // An empty container stays on one line.
          out += char + text[next];
          i = next;
        } else {
          depth++;
          out += char + "\n" + space(depth);
        }
        break;
      }
      case "}":
      case "]":
        depth--;
        out += "\n" + space(depth) + char;
        break;
      case ",":
        out += ",\n" + space(depth);
        break;
      case ":":
        out += ": ";
        break;
      case " ":
      case "\t":
      case "\n":
      case "\r":
        break;
      default:
        out += char;
    }
  }
  return out;
}

interface ResolveProblem {
  key: MessageKey;
  values?: Record<string, string>;
}

// JSON.parse turns a nonzero number such as 1e-400 into zero, so read the
// token as written to accept only a literal zero exit code.
function rawTopLevelValue(text: string, name: string) {
  let i = 0;
  const skipSpace = () => {
    while (i < text.length && /\s/.test(text[i] ?? "")) i++;
  };
  const skipString = () => {
    const start = i;
    i++;
    while (i < text.length) {
      if (text[i] === "\\") i += 2;
      else if (text[i] === '"') {
        i++;
        break;
      } else i++;
    }
    return text.slice(start, i);
  };
  const skipValue = () => {
    if (text[i] === '"') {
      skipString();
      return;
    }
    if (text[i] === "{" || text[i] === "[") {
      const open = text[i];
      const close = open === "{" ? "}" : "]";
      let depth = 0;
      while (i < text.length) {
        if (text[i] === '"') {
          skipString();
          continue;
        }
        if (text[i] === open) depth++;
        else if (text[i] === close && --depth === 0) {
          i++;
          return;
        }
        i++;
      }
      return;
    }
    while (i < text.length && !/[\s,}\]]/.test(text[i] ?? "")) i++;
  };
  skipSpace();
  if (text[i] !== "{") return undefined;
  i++;
  let found: string | undefined;
  while (i < text.length) {
    skipSpace();
    if (text[i] === "}") return found;
    if (text[i] !== '"') return found;
    const keyToken = skipString();
    let key: string;
    try {
      key = JSON.parse(keyToken) as string;
    } catch {
      return found;
    }
    skipSpace();
    if (text[i] !== ":") return found;
    i++;
    skipSpace();
    const start = i;
    skipValue();
    if (key === name) found = text.slice(start, i);
    skipSpace();
    if (text[i] !== ",") return found;
    i++;
  }
  return found;
}

function resolveProblem(value: string, agent: boolean): ResolveProblem | null {
  if (exceedsJsonLimit(value)) return { key: "resolveTooLarge" };
  let result: unknown;
  try {
    result = JSON.parse(value);
  } catch {
    return { key: "invalidJson" };
  }
  const record =
    typeof result === "object" && result !== null && !Array.isArray(result)
      ? (result as Record<string, unknown>)
      : null;
  if (agent) {
    if (!record || !hasOnlyKeys(record, ["sessionId", "text"]))
      return { key: "resolveAgentShape" };
    if (record.sessionId !== "") return { key: "resolveAgentSessionId" };
    if (typeof record.text !== "string" || whitespaceOnly.test(record.text))
      return { key: "resolveAgentText" };
    return null;
  }
  if (!record || !hasOnlyKeys(record, ["exitCode", "stdout", "stderr"]))
    return { key: "resolveCommandShape" };
  const rawExitCode = rawTopLevelValue(value, "exitCode");
  if (record.exitCode !== 0 || rawExitCode !== "0") {
    const exitCode =
      rawExitCode ?? JSON.stringify(record.exitCode) ?? String(record.exitCode);
    return {
      key: "resolveCommandExitCode",
      values: {
        exitCode: exitCode.length > 80 ? `${exitCode.slice(0, 79)}…` : exitCode,
      },
    };
  }
  if (typeof record.stdout !== "string" || typeof record.stderr !== "string")
    return { key: "resolveCommandFields" };
  return null;
}

function Resolve({ step, controls }: { step: Step; controls: Controls }) {
  const { t, lang } = useI18n();
  const errorId = useId();
  const agent = step.kind === Kind.AGENT;
  // A poll can add a failed attempt while the owner holds a draft. Keep the
  // draft for copying, but submit it only after the owner reviews the latest
  // attempt that the result will replace.
  const attempts = JSON.stringify(
    step.attempts.map((attempt) => attempt.attemptId),
  );
  const [openedAttempts] = useState(attempts);
  const [reviewedAttempts, setReviewedAttempts] = useState<string | null>(
    attempts,
  );
  const stale = attempts !== reviewedAttempts;
  const changed = attempts !== openedAttempts;
  const attemptNumber = step.attempts.length.toLocaleString(lang);
  const [value, setValue] = useState(() =>
    JSON.stringify(
      agent
        ? { text: "", sessionId: "" }
        : { exitCode: 0, stdout: "", stderr: "" },
      null,
      2,
    ),
  );
  const problem = resolveProblem(value, agent);
  return (
    <details>
      <summary>{t("resolve")}</summary>
      <div className="stack compact">
        <small>{t("resolveHint")}</small>
        <label>
          {t("resolveResult")}
          <textarea
            className="code"
            rows={5}
            spellCheck={false}
            disabled={controls.pending || controls.stale}
            aria-invalid={problem ? true : undefined}
            aria-describedby={problem ? errorId : undefined}
            value={value}
            onChange={(e) => setValue(e.target.value)}
          />
        </label>
        {problem && (
          <small id={errorId} className="field-error" role="status">
            {t(problem.key, problem.values)}
          </small>
        )}
        {stale && (
          <p role="alert">
            {t("resolveNewAttempt", { attempt: attemptNumber })}
          </p>
        )}
        {changed && (
          <label className="check">
            <input
              type="checkbox"
              checked={!stale}
              disabled={controls.pending || controls.stale}
              onChange={(e) =>
                setReviewedAttempts(e.target.checked ? attempts : null)
              }
            />
            {t("resolveReviewAttempt", { attempt: attemptNumber })}
          </label>
        )}
        <div>
          <Button
            variant={ButtonVariant.Secondary}
            disabled={controls.pending || controls.stale || !!problem || stale}
            onClick={(e) =>
              controls.send(
                Action.RESOLVE,
                step.stepId,
                JSON.stringify(JSON.parse(value)),
                e.currentTarget,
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
