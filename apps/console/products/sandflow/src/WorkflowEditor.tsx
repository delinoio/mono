// SPDX-License-Identifier: Apache-2.0
import { create, equals } from "@bufbuild/protobuf";
import { Code } from "@connectrpc/connect";
import { useInfiniteQuery, useMutation } from "@connectrpc/connect-query";
import {
  Mode,
  Vendor,
  WorkflowSchema,
  WorkflowService,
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
import { useAppShellNav } from "delino-ui/app-shell";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { useCallback, useEffect, useId, useRef, useState } from "react";
import { useI18n } from "./i18n.ts";
import {
  More,
  pagination,
  Problem,
  shouldAutoFocus,
  useRefresh,
} from "./ui.tsx";

export const methods = WorkflowService.method;
// A failed continuation keeps the loaded pages, so its retry requests that page
// again. Any other failure restarts the list from the first page.
export function retryList(list: {
  isFetchNextPageError: boolean;
  fetchNextPage(): Promise<unknown>;
  refetch(): Promise<unknown>;
}) {
  if (list.isFetchNextPageError) void list.fetchNextPage();
  else void list.refetch();
}
// SaveWorkflow measures these workflow fields in UTF-8 bytes.
const sourceByteLimit = 128 * 1024;
const constraintsByteLimit = 16 * 1024;
const intervalSecondsMin = 60;
const intervalSecondsMax = 365 * 24 * 60 * 60;
const localeNumberFormats = new Map<string, Intl.NumberFormat>();
function localeNumberFormat(lang: string): Intl.NumberFormat {
  let format = localeNumberFormats.get(lang);
  if (format === undefined) {
    format = new Intl.NumberFormat(lang, { useGrouping: true });
    localeNumberFormats.set(lang, format);
  }
  return format;
}
function groupSeparator(lang: string): string {
  return (
    localeNumberFormat(lang)
      .formatToParts(1234.5)
      .find((part) => part.type === "group")?.value ?? ""
  );
}
// Parses the repeat interval in the selected language. The field accepts
// ungrouped ASCII digits or a whole number grouped as the selected language
// displays it. A decimal separator is rejected even with a zero fraction, so
// "60.000" cannot mean 60 in one language and 60,000 in another.
function parseIntervalSeconds(text: string, lang: string): number | null {
  const trimmed = text.trim();
  if (!trimmed) return 0;
  if (!/^[0-9]+$/.test(trimmed)) {
    const group = groupSeparator(lang);
    if (!group) return null;
    const separator = /\s/u.test(group)
      ? "[ \\u00a0\\u202f]"
      : group.replace(/[\\^$.*+?()[\]{}|]/g, "\\$&");
    if (!new RegExp(`^[0-9]{1,3}(?:${separator}[0-9]{3})+$`, "u").test(trimmed))
      return null;
  }
  const value = Number(trimmed.replace(/\D/gu, ""));
  return Number.isSafeInteger(value) &&
    value >= intervalSecondsMin &&
    value <= intervalSecondsMax
    ? value
    : null;
}
// SaveWorkflow limits a name and an event name to 200 UTF-8 bytes, not
// characters.
const nameByteLimit = 200;
// The SandFlow worker builds a program only from a module whose first
// statement is an async default export. This mirrors the
// check of the worker: keep both in step.
// Rust's \s uses Unicode White_Space and its \b after "async" excludes
// every Unicode word character. JavaScript's \s and \b differ on both.
// The worker uses Rust's linear-time regex engine, but JavaScript backtracks.
// A nested `\s+` inside the repeated group, or a block comment that can grow to
// a later `*/`, makes a failed match take exponential time. So the pattern
// consumes one whitespace character per step and fixes each block comment with
// a lookahead and a backreference (an atomic group). Remove this workaround
// when the editor can match with a linear-time regex engine. A stray `*/`
// after a block comment now ends the prefix, where the worker could extend the
// comment to it; such a source is not valid TypeScript.
const typescriptEntry =
  /^(?:\p{White_Space}|\/\/[^\n]*\n|(?=(\/\*[\s\S]*?\*\/))\1)*export\p{White_Space}+default\p{White_Space}+async(?![\p{Alphabetic}\p{M}\p{Nd}\p{Pc}\p{Join_Control}])/u;
// SaveWorkflow stores nothing when it fails with one of these codes. Any other
// failure, such as a lost response, can follow a stored workflow.
const storedNothing: ReadonlySet<Code> = new Set([
  Code.Aborted,
  Code.AlreadyExists,
  Code.FailedPrecondition,
  Code.InvalidArgument,
  Code.NotFound,
  Code.PermissionDenied,
  Code.ResourceExhausted,
  Code.Unauthenticated,
]);
const sample = `export default async function workflow(input: unknown) {
  const report = await command('List files', ['ls', '-la'])
  const approved = await approval('Review results', 'Analyze the file list?')
  if (!approved) return report
  return await agent('Analyze', 'Summarize these files: ' + JSON.stringify(report))
}`;

export function Editor({
  initial,
  saved,
  reload,
  retryUnresolvedConflict,
  conflictNotRefreshed = false,
  drafting,
  organizationId,
  visible = true,
  uncertain: retainedUncertain,
  setUncertain: retainUncertain,
  setDirty,
  createPending,
  setCreatePending,
}: {
  initial?: Workflow;
  organizationId: string;
  visible?: boolean;
  saved(workflow: Workflow): void;
  reload(rejected?: {
    workflowId?: string;
    revision?: number;
  }): Promise<boolean>;
  retryUnresolvedConflict?(): void;
  conflictNotRefreshed?: boolean;
  drafting?(): void;
  // The owner of the new-workflow editor keeps the uncertain create result,
  // so a replacement editor still warns after this one unmounts.
  uncertain?: boolean;
  setUncertain?(uncertain: boolean): void;
  setDirty?(dirty: boolean): void;
  // The owner also keeps a pending create, so a replacement editor cannot send
  // a second create before the first request settles.
  createPending?: boolean;
  setCreatePending?(pending: boolean): void;
}) {
  const { t, lang } = useI18n();
  const refresh = useRefresh();
  const nav = useAppShellNav();
  const [autoFocus] = useState(shouldAutoFocus);
  const [blank] = useState(() =>
    create(WorkflowSchema, {
      mode: Mode.GOAL,
      vendor: Vendor.OPENAI_CODEX,
      organizationId,
    }),
  );
  // Unsaved changes keep their base revision. Without changes, the form shows
  // the stored workflow and follows its newer revisions.
  const [edits, edit] = useState<{ base: Workflow; draft: Workflow }>();
  const base = edits?.base ?? initial ?? blank;
  const draft = edits?.draft ?? base;
  // Keep the typed interval text separate from the draft that pins the base
  // revision. The text belongs to one base revision and one validation
  // language, so a newer loaded revision replaces it and a language change
  // reformats an accepted interval instead of parsing its text again.
  const [intervalDraft, setIntervalDraft] = useState<{
    text: string;
    seconds: number | null;
    lang: string;
    revision: number;
  }>();
  const activeInterval =
    intervalDraft?.revision === base.revision ? intervalDraft : undefined;
  const intervalText = activeInterval
    ? activeInterval.seconds === null || activeInterval.lang === lang
      ? activeInterval.text
      : activeInterval.seconds
        ? localeNumberFormat(lang).format(activeInterval.seconds)
        : ""
    : draft.intervalSeconds
      ? String(draft.intervalSeconds)
      : "";
  const intervalSeconds = activeInterval
    ? activeInterval.seconds
    : parseIntervalSeconds(intervalText, lang);
  const intervalInvalid = intervalSeconds === null;
  // The source of the other authoring mode, after the owner switched modes.
  const [alternative, setAlternative] =
    useState<Pick<Workflow, "mode" | "source">>();
  const revert = useCallback(() => {
    edit(undefined);
    setAlternative(undefined);
    setIntervalDraft(undefined);
  }, []);
  const alternativeDirty = Boolean(
    alternative &&
    alternative.source !== (alternative.mode === Mode.TYPESCRIPT ? sample : ""),
  );
  useEffect(() => {
    setDirty?.(Boolean(edits) || alternativeDirty);
  }, [edits, alternativeDirty, setDirty]);
  const goal = draft.mode === Mode.GOAL;
  const sourceTooLong =
    new TextEncoder().encode(draft.source).length > sourceByteLimit;
  const constraintsTooLong =
    goal &&
    new TextEncoder().encode(draft.constraints).length > constraintsByteLimit;
  const nameTooLong =
    new TextEncoder().encode(draft.name).length > nameByteLimit;
  // SaveWorkflow treats a blank name as invalid, so the form reports it before
  // sending. JavaScript trim() keeps U+0085 NEXT LINE, which SaveWorkflow
  // strips as Unicode whitespace, so match White_Space and U+FEFF (which trim
  // removes).
  const nameBlank = /^[\p{White_Space}\uFEFF]*$/u.test(draft.name);
  // Counts the submissions that the name stopped.
  const [nameRejections, rejectName] = useState(0);
  const nameError = nameTooLong
    ? t("nameTooLong")
    : nameRejections && nameBlank
      ? t("nameRequired")
      : undefined;
  const nameErrorId = useId();
  const eventNameTooLong =
    new TextEncoder().encode(draft.eventName.trim()).length > nameByteLimit;
  // Counts the submissions that the event name stopped.
  const [eventNameRejections, rejectEventName] = useState(0);
  const eventNameErrorId = useId();
  const eventNameField = useRef<HTMLDivElement>(null);
  const eventNameInput = useRef<HTMLTextAreaElement>(null);
  const sourceBlank = !draft.source.trim();
  const [sourceRejections, rejectSource] = useState(0);
  const sourceRequiredId = useId();
  const profileRequiredId = useId();
  // The server checks only the syntax of a profile ID, so a removed profile
  // would save. When every page of the list has loaded and the draft's profile
  // is absent, the profile is gone. Until then, and after a failed read, the
  // absence is unproven and the ID stays selectable.
  const profiles = useProfiles(organizationId);
  const profileUnavailable = Boolean(
    draft.runnerProfileId &&
    profiles.list.isSuccess &&
    !profiles.list.hasNextPage &&
    !profiles.options.some(([id]) => id === draft.runnerProfileId),
  );
  const profileUnavailableId = useId();
  const profileEmptyId = useId();
  // A TypeScript module without the async default export cannot start a run,
  // including a blank or whitespace-only source, so the editor flags it before
  // Save presents the workflow as runnable.
  const entryMissing = !goal && !typescriptEntry.test(draft.source);
  const entryMissingId = useId();
  const sourceTooLongId = useId();
  const constraintsTooLongId = useId();
  const intervalErrorId = useId();
  // Save stays disabled without a profile, so the form says why.
  const profileMissing = !draft.runnerProfileId || profileUnavailable;
  const nameField = useRef<HTMLDivElement>(null);
  const nameInput = useRef<HTMLInputElement>(null);
  const sourceField = useRef<HTMLDivElement>(null);
  const sourceInput = useRef<HTMLTextAreaElement>(null);
  const saveError = useRef<HTMLDivElement>(null);
  // A create without a definite answer can have stored the workflow, so another
  // create can make a copy. Only the owner can decide that.
  const [localUncertain, setLocalUncertain] = useState(false);
  const uncertain = retainedUncertain ?? localUncertain;
  const setUncertain = retainUncertain ?? setLocalUncertain;
  const [confirmCopy, setConfirmCopy] = useState(false);
  const save = useMutation(methods.saveWorkflow, {
    onSuccess: ({ workflow }) => {
      setCreatePending?.(false);
      // A successful response without the saved workflow cannot confirm the
      // create. Refresh the list; warn even when this editor unmounted, so that
      // another create needs the owner's confirmation.
      if (!workflow) setUncertain(true);
      // Complete the save while reads such as the runner profile list refresh
      // in the background.
      void refresh();
    },
    onError: (error, request) => {
      setCreatePending?.(false);
      // A conflict means that the cached revision is stale. Read the newer one,
      // A conflict means that the cached revision is stale. Read the newer one,
      // so that the next editor starts from it. Report the rejection without
      // waiting for background reads such as the runner profile list; the
      // recovery keeps the rejected revision blocked until the current one loads.
      if (error.code === Code.Aborted) {
        void reload({
          workflowId: request.workflow?.workflowId,
          revision: request.workflow?.revision,
        });
        return;
      }
      if (request.workflow?.workflowId || storedNothing.has(error.code)) return;
      setUncertain(true);
      // Show the workflow if it was stored. Do not delay the warning for this.
      void refresh();
    },
  });
  const pending = save.isPending || Boolean(createPending);
  function send() {
    // A profile refresh can invalidate the selection while the warning is open.
    if (profileMissing) return;
    drafting?.();
    // A save of the unchanged form still submits the loaded revision. Pin that
    // draft so a conflict keeps the submitted definition for copying instead of
    // replacing it with a newer revision before the owner leaves Edit.
    if (!edits) edit({ base, draft });
    setCreatePending?.(true);
    save.mutate(
      {
        workflow: {
          ...draft,
          intervalSeconds: intervalSeconds ?? draft.intervalSeconds,
          eventName: draft.eventName.trim(),
          constraints: goal ? draft.constraints : "",
          allowDelegation: goal && draft.allowDelegation,
        },
      },
      {
        onSuccess: ({ workflow }) => {
          if (!workflow) return;
          revert();
          saved(workflow);
        },
      },
    );
  }
  // The draft keeps the revision that it started from. A newer stored revision
  // makes a save fail, so the editor reports the conflict before any save.
  const stale = Boolean(edits && initial && base.revision !== initial.revision);
  const conflicted =
    !save.isPending && (stale || save.error?.code === Code.Aborted);
  const { reset: resetSave } = save;
  const update = (change: Partial<Workflow>, interval = intervalDraft) => {
    drafting?.();
    // A rejected save error describes the draft that was sent, not this edit.
    // Keep an aborted save, which reports a conflict with a newer revision.
    if (save.isError && save.error?.code !== Code.Aborted) resetSave();
    const next = { ...draft, ...change };
    // An invalid interval text is an unsaved edit even when its draft value
    // still matches an Off interval in the saved workflow.
    const invalidInterval =
      interval?.revision === base.revision && interval.seconds === null;
    edit(
      equals(WorkflowSchema, next, base) && !invalidInterval
        ? undefined
        : { base, draft: next },
    );
  };
  // A newer revision can arrive while a save is pending or as Edit closes.
  // Discard the draft only after the warning has appeared in the visible editor.
  const showedConflict = useRef(false);
  useEffect(() => {
    if (visible) {
      showedConflict.current = conflicted;
    } else if (showedConflict.current) {
      showedConflict.current = false;
      revert();
      resetSave();
    }
  }, [visible, conflicted, revert, resetSave]);
  // A small screen does not show the whole form. These effects run after the
  // message renders, so that it is in view together with its target.
  useEffect(() => {
    if (nameRejections) reveal(nameInput.current, nameField.current);
  }, [nameRejections]);
  useEffect(() => {
    if (sourceRejections) reveal(sourceInput.current, sourceField.current);
  }, [sourceRejections]);
  useEffect(() => {
    if (eventNameRejections)
      reveal(eventNameInput.current, eventNameField.current);
  }, [eventNameRejections]);
  // A hidden editor or an open compact navigation drawer cannot show its
  // message. A save error that arrives there comes into view when the editor
  // is visible and the drawer is closed, and each error does so once.
  const revealedError = useRef<Error>(null);
  useEffect(() => {
    if (
      !visible ||
      !save.error ||
      nav?.open ||
      revealedError.current === save.error
    )
      return;
    const target = saveError.current;
    target?.focus({ preventScroll: true });
    // The browser can refuse focus while another modal still makes the editor
    // inert. Keep the error unrevealed so the next effect attempt retries it.
    if (!target || document.activeElement !== target) return;
    revealedError.current = save.error;
    target.scrollIntoView({ block: "nearest" });
  }, [visible, save.error, nav?.open]);
  return (
    <form
      className="stack"
      onSubmit={(event) => {
        event.preventDefault();
        if (
          pending ||
          conflicted ||
          conflictNotRefreshed ||
          profileMissing ||
          sourceTooLong ||
          constraintsTooLong ||
          intervalInvalid
        )
          return;
        if (nameTooLong || nameBlank) {
          // An error from an earlier attempt does not describe this draft.
          save.reset();
          rejectName((count) => count + 1);
          return;
        }
        if (entryMissing) return;
        if (sourceBlank) {
          save.reset();
          rejectSource((count) => count + 1);
          return;
        }
        if (eventNameTooLong) {
          save.reset();
          rejectEventName((count) => count + 1);
          return;
        }
        if (uncertain) setConfirmCopy(true);
        else send();
      }}
    >
      <fieldset className="stack" disabled={save.isPending}>
        <div className="columns">
          <div ref={nameField} className="stack compact">
            <label>
              {t("name")}
              <input
                ref={nameInput}
                autoFocus={autoFocus}
                value={draft.name}
                // Not `required`: the browser would report an empty name in
                // its own language and skip the localized error.
                aria-required="true"
                aria-invalid={nameError ? true : undefined}
                aria-describedby={nameError ? nameErrorId : undefined}
                onChange={(e) => update({ name: e.target.value })}
              />
            </label>
            {nameError && (
              <small id={nameErrorId} className="field-error" role="status">
                {nameError}
              </small>
            )}
          </div>
          <label>
            {t("mode")}
            <select
              value={draft.mode}
              onChange={(e) => {
                const mode = Number(e.target.value);
                const source =
                  alternative?.mode === mode ? alternative.source : undefined;
                setAlternative({ mode: draft.mode, source: draft.source });
                update({ mode, source: source ?? (goal ? sample : "") });
              }}
            >
              <option value={Mode.GOAL}>{t("goal")}</option>
              <option value={Mode.TYPESCRIPT}>TypeScript</option>
            </select>
          </label>
        </div>
        <div ref={sourceField} className="stack compact">
          <label>
            {goal ? t("goal") : "TypeScript"}
            <textarea
              ref={sourceInput}
              rows={goal ? 5 : 11}
              spellCheck={goal}
              className={goal ? "" : "code"}
              required
              aria-invalid={
                sourceTooLong ||
                (sourceRejections && sourceBlank) ||
                entryMissing
                  ? true
                  : undefined
              }
              aria-describedby={
                sourceTooLong
                  ? sourceTooLongId
                  : entryMissing
                    ? entryMissingId
                    : sourceRejections && sourceBlank
                      ? sourceRequiredId
                      : undefined
              }
              value={draft.source}
              onChange={(e) => update({ source: e.target.value })}
            />
          </label>
          {sourceTooLong ? (
            <small id={sourceTooLongId} className="field-error" role="status">
              {t("sourceTooLong")}
            </small>
          ) : entryMissing ? (
            <small id={entryMissingId} className="field-error" role="status">
              {t("entryMissing")}
            </small>
          ) : sourceRejections && sourceBlank ? (
            <small id={sourceRequiredId} className="field-error" role="status">
              {t("sourceRequired")}
            </small>
          ) : null}
        </div>
        {goal ? (
          <>
            <div className="stack compact">
              <label>
                {t("constraints")}
                <textarea
                  rows={3}
                  aria-invalid={constraintsTooLong ? true : undefined}
                  aria-describedby={
                    constraintsTooLong ? constraintsTooLongId : undefined
                  }
                  value={draft.constraints}
                  onChange={(e) => update({ constraints: e.target.value })}
                />
              </label>
              {constraintsTooLong ? (
                <small
                  id={constraintsTooLongId}
                  className="field-error"
                  role="status"
                >
                  {t("constraintsTooLong")}
                </small>
              ) : null}
            </div>
            <label className="check">
              <input
                type="checkbox"
                checked={draft.allowDelegation}
                onChange={(e) => update({ allowDelegation: e.target.checked })}
              />
              {t("delegate")}
            </label>
          </>
        ) : (
          <details>
            <summary>{t("sdk")}</summary>
            <p>{t("replay")}</p>
            <pre>{`agent(name, prompt, options?)
command(name, argv, options?)
approval(name, prompt, options?)
sleep(ms, options?)
waitForEvent(name, options?)

options = { retries: 1, group: 'parallel' }

// parent refers to the one-based ordinal of an earlier operation.
const files = await command('List files', ['ls', '-la'])
await agent('Analyze', 'Summarize: ' + files.stdout, { parent: 1 })`}</pre>
          </details>
        )}
        <hr />
        <h2>{t("runtime")}</h2>
        <div className="columns">
          <ProfilePicker
            profiles={profiles}
            value={draft.runnerProfileId}
            unavailable={profileUnavailable}
            unavailableId={profileUnavailableId}
            emptyId={profileEmptyId}
            onChange={(runnerProfileId) => update({ runnerProfileId })}
          />
          <label>
            {t("vendor")}
            <select
              value={draft.vendor}
              onChange={(e) => update({ vendor: Number(e.target.value) })}
            >
              <option value={Vendor.OPENAI_CODEX}>OpenAI Codex</option>
              <option value={Vendor.CLAUDE_CODE}>Claude Code</option>
            </select>
          </label>
        </div>
        <small>
          {t("profileHint")}{" "}
          <a
            href={"/orgs/" + encodeURIComponent(organizationId) + "/sandrun"}
            target="_blank"
            rel="noreferrer"
          >
            SandRun ↗
          </a>{" "}
          ·{" "}
          <a
            href={"/orgs/" + encodeURIComponent(organizationId) + "/sandcrew"}
            target="_blank"
            rel="noreferrer"
          >
            SandCrew ↗
          </a>
        </small>
        <hr />
        <h2>{t("triggers")}</h2>
        <div className="columns">
          <div className="stack compact">
            <label>
              {t("interval")}
              <input
                type="text"
                inputMode="numeric"
                placeholder={t("off")}
                value={intervalText}
                aria-invalid={intervalInvalid ? true : undefined}
                aria-describedby={intervalInvalid ? intervalErrorId : undefined}
                onChange={(e) => {
                  const value = e.target.value;
                  const seconds = parseIntervalSeconds(value, lang);
                  const next = {
                    text: value,
                    seconds,
                    lang,
                    revision: base.revision,
                  };
                  setIntervalDraft(next);
                  update({ intervalSeconds: seconds ?? 0 }, next);
                }}
              />
            </label>
            {intervalInvalid && (
              <small id={intervalErrorId} className="field-error" role="status">
                {t("intervalInvalid")}
              </small>
            )}
          </div>
          <div ref={eventNameField} className="stack compact">
            <label>
              {t("eventName")}
              {/* A single-line input strips line breaks from its visible value,
                  so editing a stored identifier with an embedded line break
                  would drop that break. A one-row textarea keeps the stored
                  value, including its line breaks, while editing. */}
              {/* No maxLength: it counts UTF-16 units and truncates silently. */}
              <textarea
                ref={eventNameInput}
                rows={1}
                value={draft.eventName}
                placeholder={t("off")}
                aria-invalid={eventNameTooLong ? true : undefined}
                aria-describedby={
                  eventNameTooLong ? eventNameErrorId : undefined
                }
                onChange={(e) => update({ eventName: e.target.value })}
              />
            </label>
            {eventNameTooLong && (
              <small
                id={eventNameErrorId}
                className="field-error"
                role="status"
              >
                {t("eventNameTooLong")}
              </small>
            )}
          </div>
        </div>
        <small>{t("triggerHint")}</small>
      </fieldset>
      {(save.error || uncertain || conflicted || conflictNotRefreshed) && (
        <div ref={saveError} className="stack compact" tabIndex={-1}>
          <Problem error={save.error} />
          {conflicted && <p role="alert">{t("saveConflict")}</p>}
          {conflictNotRefreshed && (
            <>
              <p role="alert">{t("workflowConflictNotRefreshed")}</p>
              <Button
                type="button"
                variant={ButtonVariant.Secondary}
                size={ButtonSize.Small}
                onClick={() => retryUnresolvedConflict?.()}
              >
                {t("retry")}
              </Button>
            </>
          )}
          {uncertain && <p role="alert">{t("saveUncertain")}</p>}
        </div>
      )}
      <div className="stack compact">
        {!draft.runnerProfileId && !profiles.empty && (
          <small id={profileRequiredId}>{t("profileRequired")}</small>
        )}
        <div>
          <Button
            type="submit"
            disabled={
              pending ||
              profileMissing ||
              conflicted ||
              conflictNotRefreshed ||
              entryMissing ||
              sourceTooLong ||
              constraintsTooLong ||
              intervalInvalid
            }
            aria-describedby={
              profiles.empty
                ? profileEmptyId
                : profileUnavailable
                  ? profileUnavailableId
                  : profileMissing
                    ? profileRequiredId
                    : undefined
            }
          >
            {t("save")}
          </Button>
        </div>
      </div>
      <AlertDialog
        open={confirmCopy}
        onOpenChange={(next) => {
          if (!next) setConfirmCopy(false);
        }}
      >
        <AlertDialogContent>
          <AlertDialogTitle>{t("saveCopy")}</AlertDialogTitle>
          <AlertDialogDescription>
            {t("saveCopyConfirm")}
          </AlertDialogDescription>
          <AlertDialogActions>
            <AlertDialogClose variant={ButtonVariant.Secondary}>
              {t("close")}
            </AlertDialogClose>
            <AlertDialogClose
              value="confirm"
              variant={ButtonVariant.Danger}
              disabled={profileMissing}
              action={() => {
                send();
                setConfirmCopy(false);
              }}
            >
              {t("saveAnyway")}
            </AlertDialogClose>
          </AlertDialogActions>
        </AlertDialogContent>
      </AlertDialog>
    </form>
  );
}

// Focuses the target and scrolls only as far as needed to show the content.
function reveal(target: HTMLElement | null, content: HTMLElement | null) {
  target?.focus({ preventScroll: true });
  content?.scrollIntoView({ block: "nearest" });
}

function useProfiles(organizationId: string) {
  const list = useInfiniteQuery(
    methods.listRunnerProfiles,
    { organizationId, pageToken: "" },
    pagination,
  );
  const options =
    list.data?.pages.flatMap((page) =>
      page.profiles.map((p) => [p.runnerProfileId, p.name]),
    ) ?? [];
  const empty = list.isSuccess && !list.hasNextPage && options.length === 0;
  return { list, options, empty };
}

function ProfilePicker({
  profiles: { list, options, empty },
  value,
  unavailable,
  unavailableId,
  emptyId,
  onChange,
}: {
  profiles: ReturnType<typeof useProfiles>;
  value: string;
  unavailable: boolean;
  unavailableId: string;
  emptyId: string;
  onChange(id: string): void;
}) {
  const { t } = useI18n();
  return (
    <div className="stack compact">
      <label>
        {t("profile")}
        <select
          value={unavailable ? "" : value}
          required
          aria-invalid={unavailable ? true : undefined}
          aria-describedby={
            empty ? emptyId : unavailable ? unavailableId : undefined
          }
          onChange={(e) => onChange(e.target.value)}
        >
          <option value="">
            {t(
              empty
                ? "profileEmptyOption"
                : list.isLoading
                  ? "loading"
                  : "select",
            )}
          </option>
          {value && !unavailable && !options.some(([id]) => id === value) && (
            <option value={value}>{value}</option>
          )}
          {options.map(([id, name]) => (
            <option key={id} value={id}>
              {name}
            </option>
          ))}
        </select>
      </label>
      {unavailable && !empty && (
        <small id={unavailableId} className="field-error" role="status">
          {t("profileUnavailable")}
        </small>
      )}
      {empty && (
        <small id={emptyId} role="status">
          {t("profileEmpty")}
        </small>
      )}
      <Problem error={list.error} />
      <More list={list} />
      {list.isError && (
        <button type="button" onClick={() => retryList(list)}>
          {t("retry")}
        </button>
      )}
    </div>
  );
}
