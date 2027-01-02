// SPDX-License-Identifier: Apache-2.0
import { useEffect, useRef, useState, type SubmitEvent } from "react";
import { asArray, asRecord } from "./format";
import {
  execute,
  friendly,
  helpOf,
  stringifyExactJson,
  type Session,
  type Values,
} from "./operations";
import { t } from "./i18n";

const guidedLimits = [
  "Budget",
  "RPM",
  "Concurrency",
  "Requests",
  "Tokens",
] as const;
const guidedLists = ["Models", "Providers"] as const;
type GuidedList = (typeof guidedLists)[number];
type GuidedField = (typeof guidedLimits)[number] | GuidedList;

/** The objects of a policy that the advanced mode shows as JSON. */
const policyObjects = ["Limits", "Access"] as const;
type PolicyObject = (typeof policyObjects)[number];
const policyObjectLabels = {
  Limits: "policyForm.limitsJson",
  Access: "policyForm.accessRulesJson",
  Guard: "policyForm.contentAndToolRulesJson",
} as const;
const policyListLabels = {
  Models: "policies.allowedModels",
  Providers: "policies.allowedProviders",
} as const;

/** The text of a guided input, or `null` for an incomplete native number. */
type GuidedInput = string | null;

/** The edits of one object of the policy, which both editor modes show. */
interface ObjectEdit {
  /** The JSON that replaces the stored object. Without it, that object stays. */
  json?: string;
  /** The guided inputs that changed after `json` and apply on top of it. */
  inputs: Partial<Record<GuidedField, GuidedInput>>;
  /** The JSON as typed in the advanced mode, until the guided mode opens. */
  typed?: string;
}

/** The edits of the policy form. */
interface PolicyDraft {
  Limits: ObjectEdit;
  Access: ObjectEdit;
  Guard: string;
}

function emptyDraft(): PolicyDraft {
  // A guard pattern can contain the text that it matches, so the form never
  // shows the stored rules. An empty input keeps them.
  return { Limits: { inputs: {} }, Access: { inputs: {} }, Guard: "" };
}

const isList = (field: GuidedField): field is GuidedList =>
  (guidedLists as readonly string[]).includes(field);
const objectOf = (field: GuidedField): PolicyObject =>
  isList(field) ? "Access" : "Limits";
const prettyJson = (value: unknown) =>
  stringifyExactJson(value, undefined, 2) ?? "";

/** Checks numeric limits, including amounts inside budget windows. */
function hasUnsafeLimit(value: unknown): boolean {
  if (typeof value === "number") return !Number.isSafeInteger(value);
  return (
    value !== null &&
    typeof value === "object" &&
    Object.values(value).some(hasUnsafeLimit)
  );
}

/** Whether a JSON number token denotes an exact safe integer. */
function isSafeIntegerToken(token: string): boolean {
  const match = /^-?(\d+)(?:\.(\d+))?(?:[eE]([+-]?\d+))?$/.exec(token);
  if (!match) return false;
  const [, integerPart, fraction = "", exponent = "0"] = match;
  let value = BigInt(`${integerPart}${fraction}`);
  const exponentValue = Number(exponent);
  if (!Number.isSafeInteger(exponentValue)) return false;
  const scale = exponentValue - fraction.length;
  if (scale < 0) {
    const zeros = -scale;
    if (zeros > integerPart.length + fraction.length) {
      if (value !== 0n) return false;
    } else {
      const divisor = 10n ** BigInt(zeros);
      if (value % divisor !== 0n) return false;
      value /= divisor;
    }
  } else if (scale > 0) {
    if (value === 0n) return true;
    // The largest safe integer has 16 digits.
    if (scale > 16) return false;
    value *= 10n ** BigInt(scale);
  }
  return value <= BigInt(Number.MAX_SAFE_INTEGER);
}

/** Checks every number token of JSON text before JSON.parse can round it. */
function hasUnsafeJsonNumber(text: string): boolean {
  const numberToken = /-?(?:0|[1-9]\d*)(?:\.\d+)?(?:[eE][+-]?\d+)?/y;
  let at = 0;
  while (at < text.length) {
    const char = text[at];
    if (char === '"') {
      at++;
      while (at < text.length) {
        const inner = text[at];
        at++;
        if (inner === "\\") at++;
        else if (inner === '"') break;
      }
      continue;
    }
    if (char === "-" || (char !== undefined && char >= "0" && char <= "9")) {
      numberToken.lastIndex = at;
      const match = numberToken.exec(text);
      if (match) {
        if (!isSafeIntegerToken(match[0])) return true;
        at = numberToken.lastIndex;
        continue;
      }
    }
    at++;
  }
  return false;
}

function parsePolicyObject(
  field: keyof typeof policyObjectLabels,
  json: string,
): Values {
  let value: unknown;
  const text = json || "{}";
  try {
    value = JSON.parse(text);
  } catch {
    // Use the same localized guidance for syntax and shape errors.
  }
  const record = asRecord(value);
  const label = t(policyObjectLabels[field]);
  if (record !== value)
    throw Error(t("policyForm.enterAJsonObjectFor", { label }));
  if (
    field === "Limits" &&
    (hasUnsafeLimit(record) || hasUnsafeJsonNumber(text))
  ) {
    throw Error(
      t("policyForm.enterSafeIntegersIn", {
        label,
        max: String(Number.MAX_SAFE_INTEGER),
      }),
    );
  }
  return record;
}

/** The text of a guided input for a value of its policy object. */
function inputText(object: Values, field: GuidedField): string {
  if (isList(field)) return asArray<string>(object[field]).join(", ");
  // Zero is no limit, which the form shows as an empty input.
  return object[field] ? String(object[field]) : "";
}

/**
 * The text of a guided numeric limit, or `undefined` when its value cannot
 * appear in its number field. An unset limit shows an empty input.
 */
function guidedLimitText(value: unknown): string | undefined {
  if (value === undefined || value === null || value === 0 || value === 0n)
    return "";
  if (typeof value === "bigint") return String(value);
  if (typeof value !== "number" || !Number.isFinite(value)) return undefined;
  return String(value);
}

/** The localized error when Guided cannot show a limit of the policy. */
function guidedLimitError(limits: unknown): string | undefined {
  const record = asRecord(limits);
  for (const field of guidedLimits) {
    if (guidedLimitText(record[field]) === undefined)
      return t("policyForm.limitCannotBeDisplayed", { field });
  }
  return undefined;
}

/** Rejects limits whose value a guided number field cannot show. */
function checkGuidedLimits(limits: unknown): void {
  const error = guidedLimitError(limits);
  if (error) throw Error(error);
}

/**
 * The text of a guided list input, or `undefined` when an entry cannot appear
 * as one comma-separated value. An unset or empty list shows an empty input.
 */
function guidedListText(value: unknown): string | undefined {
  if (value === undefined || value === null) return "";
  if (!Array.isArray(value)) return undefined;
  const entries: string[] = [];
  for (const entry of value) {
    if (
      typeof entry !== "string" ||
      entry === "" ||
      entry.trim() !== entry ||
      entry.includes(",") ||
      /[\u0000-\u001f\u007f]/.test(entry)
    )
      return undefined;
    entries.push(entry);
  }
  return entries.join(", ");
}

/** The localized error when Guided cannot show a list of the policy. */
function guidedListError(access: unknown): string | undefined {
  const record = asRecord(access);
  for (const field of guidedLists) {
    if (guidedListText(record[field]) === undefined)
      return t("policyForm.listCannotBeDisplayed", {
        field: t(policyListLabels[field]),
      });
  }
  return undefined;
}

/** Rejects lists whose entries a guided comma-separated input cannot show. */
function checkGuidedLists(access: unknown): void {
  const error = guidedListError(access);
  if (error) throw Error(error);
}

/**
 * Reads a nonnegative whole number without rounding. `Number` turns a tiny
 * fraction such as `1e-400` into zero, which would remove the limit.
 */
function wholeNumber(text: string): number | undefined {
  const match = /^\+?(\d+)(?:\.(\d*))?(?:[eE]([+-]?\d+))?$/.exec(text);
  if (!match) return undefined;
  const [, integerPart, fraction = "", exponent = "0"] = match;
  let value = BigInt(`${integerPart}${fraction}`);
  const exponentValue = Number(exponent);
  if (!Number.isSafeInteger(exponentValue)) return undefined;
  const scale = exponentValue - fraction.length;
  if (scale < 0) {
    const zeros = -scale;
    if (zeros > integerPart.length + fraction.length) {
      if (value !== 0n) return undefined;
    } else {
      const divisor = 10n ** BigInt(zeros);
      if (value % divisor !== 0n) return undefined;
      value /= divisor;
    }
  } else if (scale > 0) {
    if (value === 0n) return 0;
    // The largest safe integer has 16 digits.
    if (scale > 16) return undefined;
    value *= 10n ** BigInt(scale);
  }
  if (value > BigInt(Number.MAX_SAFE_INTEGER)) return undefined;
  return Number(value);
}

/** Checks a guided input and returns its value. `undefined` removes it. */
function inputValue(field: GuidedField, text: GuidedInput) {
  if (text === null)
    throw Error(t("policyForm.enterAWholeNumberFor", { field }));
  const raw = text.trim();
  if (raw === "") return undefined;
  if (isList(field)) {
    const parts = raw.split(",").map((part) => part.trim());
    if (parts.includes(""))
      throw Error(
        t("form.removeEmptyEntriesIn", { label: t(policyListLabels[field]) }),
      );
    return parts;
  }
  const value = wholeNumber(raw);
  if (value === undefined)
    throw Error(t("policyForm.enterAWholeNumberFor", { field }));
  return value;
}

/** Applies the edits of one object to its stored value. */
function editedObject(
  field: PolicyObject,
  stored: unknown,
  edit: ObjectEdit,
): unknown {
  const base =
    edit.json === undefined ? stored : parsePolicyObject(field, edit.json);
  const inputs = Object.entries(edit.inputs) as [GuidedField, GuidedInput][];
  if (!inputs.length) return base;
  // JSON omits an undefined value, which removes the limit or restriction.
  return {
    ...asRecord(base),
    ...Object.fromEntries(
      inputs.map(([field, text]) => [field, inputValue(field, text)]),
    ),
  };
}

/** The advanced mode text of an object, without what is being typed. */
function jsonText(
  field: PolicyObject,
  stored: unknown,
  edit: ObjectEdit,
): string {
  if (edit.json !== undefined && !Object.keys(edit.inputs).length)
    return edit.json;
  return prettyJson(editedObject(field, asRecord(stored), edit));
}

/** Makes typed JSON the edit of its object, in place of the earlier edits. */
function commitTyped(stored: unknown, edit: ObjectEdit): ObjectEdit {
  const { typed, ...committed } = edit;
  if (typed === undefined) return committed;
  const json = typed === prettyJson(asRecord(stored)) ? undefined : typed;
  return { json, inputs: {} };
}

/** The message for an input that cannot be applied. */
function inputError(error: unknown): string {
  return error instanceof Error ? error.message : friendly(error);
}

/** The scope of one policy that the form reads and replaces. */
type PolicyTarget =
  | { kind: "workspace" }
  | { kind: "key"; id: string }
  | { kind: "customer"; id: string }
  | { kind: "conflict" };

/** Reads the target from the two optional scope inputs. */
function policyTarget(key: string, customer: string): PolicyTarget {
  const keyId = key.trim();
  const customerId = customer.trim();
  if (keyId && customerId) return { kind: "conflict" };
  if (keyId) return { kind: "key", id: keyId };
  if (customerId) return { kind: "customer", id: customerId };
  return { kind: "workspace" };
}

/** The identity of a target for comparing loads and drafts. */
const targetId = (target: PolicyTarget) =>
  target.kind === "workspace" || target.kind === "conflict"
    ? target.kind
    : `${target.kind}:${target.id}`;

/** Reads the stored record that `policy.set` replaces. */
async function readPolicy(
  session: Session,
  target: PolicyTarget,
  signal: AbortSignal,
): Promise<Values> {
  if (target.kind === "conflict") {
    throw Error(t("policyForm.enterAVirtualKeyOrCustomer"));
  }
  const query =
    target.kind === "key"
      ? { Key: target.id }
      : target.kind === "customer"
        ? { Customer: target.id }
        : {};
  const { data } = await execute(session, "policy.get", query, signal);
  const reply = asRecord(data);
  // The workspace policy is the first inherited layer. A customer policy is
  // the next inherited layer after it.
  const stored =
    target.kind === "key"
      ? reply.Direct
      : asArray(reply.Inherited)[target.kind === "customer" ? 1 : 0];
  // Without the record, a submission would reset each field that the person
  // did not change.
  if (!stored || typeof stored !== "object") {
    throw Error("policy.get returned no stored policy");
  }
  return stored as Values;
}

/**
 * Checks the edits and returns how to apply them to the stored record. The open
 * editor mode does not matter. `policy.set` replaces the whole record, so each
 * other field keeps its stored value, also a field that the form does not show.
 */
function policyChange(
  draft: PolicyDraft,
  shown: Values,
): (stored: Values) => Values {
  const Guard = draft.Guard.trim()
    ? parsePolicyObject("Guard", draft.Guard)
    : undefined;
  const edits = policyObjects
    .map(
      (object) => [object, commitTyped(shown[object], draft[object])] as const,
    )
    .filter(
      ([, edit]) =>
        edit.json !== undefined || Object.keys(edit.inputs).length > 0,
    );
  // Reject a bad input before the stored record is read again.
  for (const [object, edit] of edits) editedObject(object, shown[object], edit);
  return (stored) => ({
    ...stored,
    ...Object.fromEntries(
      edits.map(([object, edit]) => [
        object,
        editedObject(object, stored[object], edit),
      ]),
    ),
    ...(Guard && { Guard }),
  });
}

export function PolicyForm({
  session,
  initial,
  pending,
  blocked,
  statusFeedback,
  onTargetChange,
  onCancel,
  onSubmitParams,
}: {
  session: Session;
  initial?: Record<string, string>;
  pending: boolean;
  blocked?: boolean;
  statusFeedback: React.ReactNode;
  onTargetChange: () => void;
  onCancel: () => void;
  onSubmitParams: (params: Values) => void;
}) {
  const [advanced, setAdvanced] = useState(false);
  const [keyId, setKeyId] = useState(initial?.["Key?"] ?? "");
  const [customerId, setCustomerId] = useState(initial?.["Customer?"] ?? "");
  // The scope whose policy the form edits. It follows the inputs when the
  // person leaves them, so that a partly typed ID is not requested.
  const [target, setTarget] = useState<PolicyTarget>(() =>
    policyTarget(keyId, customerId),
  );
  const [loaded, setLoaded] = useState<{
    target: string;
    stored: Values;
    draft: PolicyDraft;
  }>();
  const [loadError, setLoadError] = useState("");
  const [loadedTarget, setLoadedTarget] = useState<string>();
  const [reading, setReading] = useState(false);
  const [confirmed, setConfirmed] = useState(false);
  const [localError, setLocalError] = useState("");
  // Why the other editor mode did not open. It shows next to the mode buttons,
  // because the end of the form can be out of view.
  const [modeError, setModeError] = useState("");
  // Cancels the reads of the shown policy when the key changes or the form
  // closes, so that a late reply changes and submits nothing.
  const reader = useRef<AbortController | null>(null);

  useEffect(() => {
    const controller = new AbortController();
    reader.current = controller;
    setLoadedTarget(undefined);
    setLoadError("");
    // The confirmation covers the policy that was shown when it was checked.
    // A different target needs a new one.
    setConfirmed(false);
    setLocalError("");
    setModeError("");
    setReading(false);
    const id = targetId(target);
    if (target.kind === "conflict") {
      setLoadError(t("policyForm.enterAVirtualKeyOrCustomer"));
      return () => controller.abort();
    }
    readPolicy(session, target, controller.signal).then(
      (stored) => {
        if (controller.signal.aborted) return;
        // Guided shows each limit as a number input and each list as
        // comma-separated text, so a stored value that an input cannot show
        // keeps the form in JSON.
        const displayError =
          guidedLimitError(stored.Limits) ?? guidedListError(stored.Access);
        if (!advanced && displayError) {
          setAdvanced(true);
          setModeError(displayError);
        }
        setLoaded((current) => ({
          target: id,
          stored,
          // Keep edits when returning to the original target after another
          // target failed to load. A successfully loaded different target
          // starts a new draft.
          draft: current?.target === id ? current.draft : emptyDraft(),
        }));
        setLoadedTarget(id);
      },
      (error) => {
        if (!controller.signal.aborted) {
          setLoadError(friendly(error));
        }
      },
    );
    return () => controller.abort();
  }, [target]);

  const id = targetId(target);
  const ready =
    loadedTarget === id && loaded?.target === id ? loaded : undefined;
  // A replacement reads the stored policy again before it submits the request.
  // Freeze the shown target and fields until that request settles so that the
  // displayed values match the submitted fields.
  const locked = pending || reading || blocked;
  /** The object below the guided inputs: the stored one or the edited JSON. */
  function underInputs(object: PolicyObject): Values {
    if (!ready) return {};
    // The guided mode opens only while this JSON can be read.
    const { json } = ready.draft[object];
    return json === undefined
      ? asRecord(ready.stored[object])
      : parsePolicyObject(object, json);
  }

  // An empty list denies everything, which an empty input cannot show.
  const listPlaceholder = (name: GuidedList, example: string) => {
    const list = underInputs("Access")[name];
    return ready?.draft.Access.inputs[name] === undefined &&
      Array.isArray(list) &&
      list.length === 0
      ? t("keys.grantsNothing")
      : example;
  };

  function edit(change: (draft: PolicyDraft) => PolicyDraft) {
    if (locked) return;
    setLoaded(
      (current) => current && { ...current, draft: change(current.draft) },
    );
  }

  function input(field: GuidedField) {
    const object = objectOf(field);
    const under = inputText(underInputs(object), field);
    const edited = ready?.draft[object].inputs[field];
    return {
      value: edited === undefined ? under : (edited ?? ""),
      readOnly: locked,
      onChange: (e: {
        target: { value: string; validity: { badInput: boolean } };
      }) => {
        const { value, validity } = e.target;
        edit((draft) => {
          const { [field]: _, ...others } = draft[object].inputs;
          // An input that shows its earlier value again is not a change.
          // An incomplete number has an empty value, but it removes nothing.
          const inputs = validity.badInput
            ? { ...others, [field]: null }
            : value === under
              ? others
              : { ...others, [field]: value };
          return { ...draft, [object]: { ...draft[object], inputs } };
        });
      },
    };
  }

  function jsonInput(object: PolicyObject) {
    const text = ready
      ? jsonText(object, ready.stored[object], ready.draft[object])
      : "";
    return {
      value: ready?.draft[object].typed ?? text,
      readOnly: locked,
      onChange: (e: { target: { value: string } }) => {
        const { value } = e.target;
        const typed = value === text ? undefined : value;
        edit((draft) => ({
          ...draft,
          [object]: { ...draft[object], typed },
        }));
      },
    };
  }

  const guardInput = {
    value: ready?.draft.Guard ?? "",
    readOnly: locked,
    onChange: (e: { target: { value: string } }) => {
      const { value } = e.target;
      edit((draft) => ({ ...draft, Guard: value }));
    },
  };

  /**
   * Opens the other editor mode, which shows the edits of this one. An edit that
   * it cannot show keeps the current mode open.
   */
  function switchMode(next: boolean) {
    if (locked || !ready || next === advanced) return;
    setLocalError("");
    setModeError("");
    if (ready) {
      const draft = { ...ready.draft };
      try {
        for (const object of policyObjects) {
          const stored = ready.stored[object];
          if (!next) draft[object] = commitTyped(stored, draft[object]);
          const edited = editedObject(object, stored, draft[object]);
          if (!next && object === "Limits") checkGuidedLimits(edited);
          if (!next && object === "Access") checkGuidedLists(edited);
        }
      } catch (error) {
        setModeError(inputError(error));
        return;
      }
      edit(() => draft);
    }
    setAdvanced(next);
  }

  function changeTarget(key: string, customer: string) {
    if (locked) return;
    const next = policyTarget(key, customer);
    if (targetId(next) === targetId(target)) return;
    setLoadedTarget(undefined);
    setTarget(next);
    onTargetChange();
  }

  async function handleSubmit(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault();
    if (locked) return;
    setLocalError("");
    setModeError("");
    const key = keyId.trim();
    const customer = customerId.trim();
    const next = policyTarget(key, customer);
    // Enter can submit from either target input. Show that policy first.
    if (targetId(next) !== targetId(target)) return changeTarget(key, customer);
    const controller = reader.current;
    if (!ready || locked || !controller) return;
    if (!confirmed) {
      setLocalError(t("policyForm.checkReplaceTheSelectedPolicy"));
      return;
    }
    let change: (stored: Values) => Values;
    try {
      change = policyChange(ready.draft, ready.stored);
    } catch (error) {
      setLocalError(inputError(error));
      return;
    }
    setReading(true);
    try {
      // Read again, so that an unchanged field keeps a value that another
      // operator stored while the form was open.
      const stored = await readPolicy(session, target, controller.signal);
      if (controller.signal.aborted) return;
      const params = change(stored);
      if (target.kind === "key") params.Key = target.id;
      else if (target.kind === "customer") params.Customer = target.id;
      else {
        // The record of the workspace policy must not name another target.
        delete params.Key;
        delete params.Customer;
      }
      onSubmitParams(params);
    } catch (error) {
      if (!controller.signal.aborted) setLocalError(friendly(error));
    } finally {
      if (!controller.signal.aborted) setReading(false);
    }
  }

  return (
    <form autoComplete="off" onSubmit={handleSubmit}>
      <p className="dialog-help">{helpOf("policy.set")}</p>
      <div className="heading">
        <div className="form-grid-2 grow">
          <label>
            <span>{t("policyForm.virtualKeyIdOptionalBlank")}</span>
            <input
              name="Key?"
              spellCheck={false}
              placeholder={t("policyForm.leaveBlankForWorkspaceDefault")}
              value={keyId}
              readOnly={locked}
              onChange={(e) => {
                if (locked) return;
                setKeyId(e.target.value);
              }}
              onBlur={() => {
                if (!locked) changeTarget(keyId, customerId);
              }}
            />
          </label>
          <label>
            <span>{t("policyForm.customerIdOptionalBlank")}</span>
            <input
              name="Customer?"
              spellCheck={false}
              placeholder={t("policyForm.leaveBlankForWorkspaceDefault")}
              value={customerId}
              readOnly={locked}
              onChange={(e) => {
                if (locked) return;
                setCustomerId(e.target.value);
              }}
              onBlur={() => {
                if (!locked) changeTarget(keyId, customerId);
              }}
            />
          </label>
        </div>
        <div
          className="segmented-inline"
          role="group"
          aria-label={t("policyForm.policyEditorMode")}
        >
          <button
            type="button"
            className={!advanced ? "seg-btn seg-btn-active" : "seg-btn"}
            aria-pressed={!advanced}
            disabled={!ready || locked}
            onClick={() => switchMode(false)}
          >
            {t("policyForm.guided")}
          </button>
          <button
            type="button"
            className={advanced ? "seg-btn seg-btn-active" : "seg-btn"}
            aria-pressed={advanced}
            disabled={!ready || locked}
            onClick={() => switchMode(true)}
          >
            {t("policyForm.advancedJson")}
          </button>
        </div>
      </div>
      {modeError && (
        <p className="notice" role="alert">
          {modeError}
        </p>
      )}

      {!ready ? (
        <p
          className={loadError ? "notice" : "notice notice-info"}
          role={loadError ? "alert" : "status"}
        >
          {loadError || t("policies.loadingPolicy")}
        </p>
      ) : !advanced ? (
        <>
          <div className="form-grid-3">
            <label>
              <span>{t("policyForm.budgetMicroUsd")}</span>
              <input
                type="number"
                min={0}
                placeholder={t("common.unlimited")}
                {...input("Budget")}
              />
            </label>
            <label>
              <span>{t("common.requestsMinRpm")}</span>
              <input
                type="number"
                min={0}
                placeholder={t("common.unlimited")}
                {...input("RPM")}
              />
            </label>
            <label>
              <span>{t("policyForm.concurrency")}</span>
              <input
                type="number"
                min={0}
                placeholder={t("common.unlimited")}
                {...input("Concurrency")}
              />
            </label>
          </div>
          <div className="form-grid-2">
            <label>
              <span>{t("policyForm.requestCapOptional")}</span>
              <input
                type="number"
                min={0}
                placeholder={t("common.unlimited")}
                {...input("Requests")}
              />
            </label>
            <label>
              <span>{t("policyForm.tokenCapOptional")}</span>
              <input
                type="number"
                min={0}
                placeholder={t("common.unlimited")}
                {...input("Tokens")}
              />
            </label>
          </div>
          <div className="form-grid-2">
            <label>
              <span>{t("policyForm.allowedModelsCommaSeparatedOptional")}</span>
              <input
                spellCheck={false}
                placeholder={listPlaceholder(
                  "Models",
                  "coding-primary, fast-triage",
                )}
                {...input("Models")}
              />
            </label>
            <label>
              <span>
                {t("policyForm.allowedProvidersCommaSeparatedOptional")}
              </span>
              <input
                spellCheck={false}
                placeholder={listPlaceholder("Providers", "openai, anthropic")}
                {...input("Providers")}
              />
            </label>
          </div>
          <label>
            <span>{t(policyObjectLabels.Guard)}</span>
            <textarea
              className="code-input"
              spellCheck={false}
              placeholder={t("policyForm.leaveBlankToKeepTheStoredRules")}
              {...guardInput}
            />
          </label>
        </>
      ) : (
        <>
          <label>
            <span>{t(policyObjectLabels.Limits)}</span>
            <textarea
              className="code-input"
              spellCheck={false}
              {...jsonInput("Limits")}
            />
          </label>
          <label>
            <span>{t(policyObjectLabels.Access)}</span>
            <textarea
              className="code-input"
              spellCheck={false}
              {...jsonInput("Access")}
            />
          </label>
          <label>
            <span>{t(policyObjectLabels.Guard)}</span>
            <textarea
              className="code-input"
              spellCheck={false}
              placeholder={t("policyForm.leaveBlankToKeepTheStoredRules")}
              {...guardInput}
            />
          </label>
        </>
      )}

      <label className="field-check">
        <span>{t("policyForm.replaceTheSelectedPolicy")}</span>
        <input
          type="checkbox"
          required
          checked={confirmed}
          disabled={locked}
          onChange={(e) => setConfirmed(e.target.checked)}
        />
      </label>
      {localError && (
        <p className="notice" role="alert">
          {localError}
        </p>
      )}
      {statusFeedback}
      <div className="dialog-footer">
        <button
          type="button"
          className="secondary"
          disabled={pending}
          onClick={onCancel}
        >
          {t("common.cancel")}
        </button>
        <button className="primary" disabled={locked || !ready}>
          {t("common.replacePolicy")}
        </button>
      </div>
    </form>
  );
}
