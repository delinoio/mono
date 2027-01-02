// SPDX-License-Identifier: Apache-2.0
import {
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type SubmitEvent,
} from "react";
import { ConnectAccountForm, OwnAccountCheck, PoolForm } from "./account-forms";
import { AliasRouteBuilder } from "./alias-route-builder";
import {
  asArray,
  asRecord,
  BadgeTone,
  dateTimeInputValue,
  formatCell,
  redactValue,
  sameValue,
} from "./format";
import { pageLabel, type Page } from "./navigation";
import {
  canOperate,
  canAccess,
  changedModel,
  modelIdentity,
  confirmationAction,
  execute,
  friendly,
  FormInputError,
  inputFor,
  getHost,
  helpOf,
  ManagementError,
  operationFor,
  operations,
  presetProvider,
  teamTargetLabel,
  type Action,
  type Directory,
  type Field,
  type Result,
  type Session,
  type Values,
} from "./operations";
import { t } from "./i18n";
import { PolicyForm } from "./policy-form";
import { ResultContent } from "./result";
import { Badge, RawJsonDetails } from "./ui";
import {
  isKeyVersionActive,
  useVirtualKeyClock,
  virtualKeysById,
  virtualKeyStatus,
  VirtualKeyStatus,
} from "./virtual-key-lifecycle";

type Method = Action | "config.apply";
type Choice = { value: string; label: string };
interface Confirmation {
  method: "config.apply" | "config.rollback" | "backup.restore";
  params: Values;
}

interface CredentialRotation {
  provider: string;
  name: string;
  /** The binding when the source reports it. An empty string means no account. */
  account?: string;
}

export type DialogView =
  | { row: Values; page: Page }
  | {
      action: Action;
      initial?: Record<string, string>;
      // UTC instants displayed as local dates until the operator edits them.
      initialDates?: Record<string, string>;
      // UTC instants of prefilled date fields that keep their original offset
      // when an edited local time falls in a repeated hour.
      initialInstants?: Record<string, string>;
      // The provider row that an open Delete form selected.
      provider?: Values;
      choices?: Record<string, Choice[]>;
      locked?: string[];
      credentialRotation?: CredentialRotation;
      // Called with the submitted input after the request succeeds, for page
      // state that a workspace refresh does not load again.
      onSuccess?: (params: Values) => void;
      initialNotice?: string | ManagementError;
      onUnverified?: (params: Values, notice: string | ManagementError) => void;
    }
  | {
      method: Method;
      result: Result;
      confirmation?: Confirmation;
      // The result of a confirmed request. Restore and rollback reuse their
      // preview method, so the method alone cannot tell the phases apart.
      applied?: boolean;
    };

const keyActions: { action: Action; requiresActivePrimary?: boolean }[] = [
  { action: "policy.get" },
  { action: "key.derive", requiresActivePrimary: true },
  { action: "key.update", requiresActivePrimary: true },
  { action: "key.rotate", requiresActivePrimary: true },
  { action: "key.schedule", requiresActivePrimary: true },
  { action: "key.cancel", requiresActivePrimary: true },
  { action: "key.revoke" },
];

function requiresActivePrimary(action: Action) {
  return keyActions.some(
    (entry) => entry.action === action && entry.requiresActivePrimary,
  );
}

/** A key action stays available only while its own primary key is active. */
function isActivePrimaryKey(
  key: Values | undefined,
  byId: ReadonlyMap<string, Values>,
  now: number,
) {
  return Boolean(
    key &&
    !key.ParentID &&
    virtualKeyStatus(key, byId, now) === VirtualKeyStatus.Active,
  );
}

function isAccessCreation(action: Action) {
  return (
    action === "organization.create" ||
    action === "team.create" ||
    action === "workspace.create" ||
    action === "service.create"
  );
}

const noVirtualKeys: readonly Values[] = [];

const confirmLabels = {
  "config.apply": "dialog.applyRevision",
  "config.rollback": "dialog.rollBack",
  "backup.restore": "dialog.restoreBackup",
} as const;

const destructiveMethods = new Set<Method>([
  "provider.delete",
  "credential.revoke",
  "alias.delete",
  "pool.delete",
  "cache.invalidate",
  "key.cancel",
  "key.rotate",
  "key.revoke",
  "run.stop",
  "role.remove",
  "service.revoke",
  "session.revoke",
  "video.cancel",
]);

function isWide(view: DialogView) {
  if ("row" in view) return true;
  if ("action" in view) {
    return view.action === "alias.set" || view.action === "policy.set";
  }
  if ("result" in view) {
    return (
      view.method === "run.get" ||
      view.method === "playground" ||
      view.method === "model.compare" ||
      view.method === "config.preview" ||
      view.method === "config.import" ||
      view.method === "backup.restore"
    );
  }
  return false;
}

// A validation alert above the footer can push a focused submit button out of
// view, so keep focus on the field that failed validation.
function focusInvalidField(form: HTMLFormElement, error: unknown) {
  if (!(error instanceof FormInputError)) return;
  const target = form.elements.namedItem(error.field);
  if (target instanceof HTMLElement) target.focus();
}

const focusableSelector =
  "button:not([disabled]), a[href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), summary, [tabindex]:not([tabindex='-1'])";

function usableControls(root: HTMLElement): HTMLElement[] {
  return Array.from(
    root.querySelectorAll<HTMLElement>(focusableSelector),
  ).filter(
    (control) =>
      control.tabIndex >= 0 &&
      control.getAttribute("aria-hidden") !== "true" &&
      control.closest("[inert], [hidden]") === null,
  );
}

/**
 * The last usable control before `reference` in DOM order, so the next Tab
 * reaches `reference` again when it is usable.
 */
function lastUsableControlBefore(
  root: HTMLElement,
  reference: HTMLElement | null,
): HTMLElement | null {
  const controls = usableControls(root);
  if (controls.length === 0) return null;
  if (reference) {
    const before = controls.filter(
      (control) =>
        control !== reference &&
        (control.compareDocumentPosition(reference) &
          Node.DOCUMENT_POSITION_FOLLOWING) !==
          0,
    );
    if (before.length > 0) return before[before.length - 1] ?? null;
  }
  return controls[0] ?? null;
}

function Input({
  field: [key, label, kind = "text", preset, max],
  initial,
  choices,
  readOnly,
  pending,
  selectedValue,
  onSelectedValueChange,
  onEdit,
  invalid,
  errorId,
  errorMessage,
}: {
  field: Field;
  initial?: string;
  choices?: Choice[];
  readOnly?: boolean;
  pending?: boolean;
  selectedValue?: string;
  onSelectedValueChange?: (value: string) => void;
  onEdit?: (value: string) => void;
  invalid?: boolean;
  errorId?: string;
  errorMessage?: string;
}) {
  const optional = key.endsWith("?");
  const title = optional ? t("form.optional", { label: t(label) }) : t(label);
  const control = useRef<
    HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement | null
  >(null);
  useLayoutEffect(() => {
    control.current?.setCustomValidity(invalid ? errorMessage || " " : "");
  }, [invalid, errorMessage]);
  const controlRef = (
    node: HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement | null,
  ) => {
    control.current = node;
  };
  const validation = {
    "aria-invalid": invalid || undefined,
    "aria-describedby": invalid ? errorId : undefined,
    "aria-errormessage": invalid ? errorId : undefined,
  };
  const props = {
    name: key,
    required: !optional,
    spellCheck: false,
    defaultValue: initial ?? preset,
    ...validation,
  };
  if (kind === "check") {
    return (
      <label className="field-check">
        <span>{title}</span>
        <input
          {...validation}
          ref={controlRef}
          name={key}
          required={!optional}
          type="checkbox"
          disabled={pending}
          defaultChecked={props.defaultValue === "on"}
          onChange={(event) => onEdit?.(String(event.currentTarget.checked))}
        />
      </label>
    );
  }
  return (
    <label>
      <span>{title}</span>
      {choices ? (
        <select
          {...validation}
          ref={controlRef}
          name={key}
          required={!optional}
          spellCheck={false}
          disabled={pending}
          {...(selectedValue === undefined
            ? { defaultValue: props.defaultValue }
            : { value: selectedValue })}
          onChange={(event) => {
            onSelectedValueChange?.(event.currentTarget.value);
            onEdit?.(event.currentTarget.value);
          }}
          onBlur={(event) => onEdit?.(event.currentTarget.value)}
        >
          <option value="">—</option>
          {choices.map(({ value, label }) => (
            <option key={value} value={value}>
              {label}
            </option>
          ))}
        </select>
      ) : Array.isArray(kind) ? (
        <select
          {...props}
          ref={controlRef}
          disabled={pending}
          onChange={(event) => onEdit?.(event.currentTarget.value)}
          onBlur={(event) => onEdit?.(event.currentTarget.value)}
        >
          {kind.map((value) => (
            <option key={value}>{value}</option>
          ))}
        </select>
      ) : kind === "area" || kind === "json" ? (
        <textarea
          {...props}
          ref={controlRef}
          readOnly={Boolean(readOnly || pending)}
          className={kind === "json" ? "code-input" : undefined}
          onChange={(event) => onEdit?.(event.currentTarget.value)}
          onBlur={(event) => onEdit?.(event.currentTarget.value)}
        />
      ) : (
        <input
          {...props}
          ref={controlRef}
          readOnly={Boolean(readOnly || pending)}
          type={
            kind === "date" ? "datetime-local" : kind === "list" ? "text" : kind
          }
          min={kind === "number" ? 0 : undefined}
          max={kind === "number" ? max : undefined}
          onChange={(event) => onEdit?.(event.currentTarget.value)}
          onBlur={(event) => onEdit?.(event.currentTarget.value)}
        />
      )}
    </label>
  );
}

/** `initial.OwnAccount` asks for the confirmation of a person's own account. */
function CredentialForm({
  initial,
  rotation,
  pending,
  blocked,
  statusFeedback,
  onCancel,
  onSubmitParams,
}: {
  initial?: Record<string, string>;
  rotation?: CredentialRotation;
  pending: boolean;
  blocked?: boolean;
  statusFeedback: React.ReactNode;
  onCancel: () => void;
  onSubmitParams: (params: Values) => void;
}) {
  const [sourceMode, setSourceMode] = useState<"secret" | "ref">("secret");
  const [localError, setLocalError] = useState("");

  function handleSubmit(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault();
    if (pending || blocked) return;
    setLocalError("");
    const form = event.currentTarget;
    try {
      const formData = new FormData(form);
      if (sourceMode === "secret") formData.delete("Ref?");
      else formData.delete("Secret?");
      if (rotation) {
        formData.set("Provider", rotation.provider);
        formData.set("Name", rotation.name);
        formData.delete("Account?");
      }
      const params = inputFor(operationFor("credential.set"), formData);
      if (initial?.OwnAccount) params.OwnAccount = true;
      onSubmitParams(params);
    } catch (error) {
      setLocalError(
        error instanceof Error
          ? error.message
          : t("credentialForm.checkYourInput"),
      );
      focusInvalidField(form, error);
    }
  }

  return (
    <form autoComplete="off" onSubmit={handleSubmit}>
      <p className="dialog-help">{helpOf("credential.set")}</p>
      <div className="form-grid-2">
        <Input
          field={["Provider", "field.providerName"]}
          initial={rotation?.provider ?? initial?.Provider}
          readOnly={Boolean(rotation)}
          pending={pending}
        />
        <Input
          field={["Name", "common.name"]}
          initial={rotation?.name ?? initial?.Name}
          readOnly={Boolean(rotation)}
          pending={pending}
        />
      </div>
      {!getHost() && (
        <div
          className="segmented-inline"
          role="group"
          aria-label={t("credentialForm.credentialSource")}
        >
          <button
            type="button"
            className={
              sourceMode === "secret" ? "seg-btn seg-btn-active" : "seg-btn"
            }
            aria-pressed={sourceMode === "secret"}
            disabled={pending}
            onClick={() => setSourceMode("secret")}
          >
            {t("credentialForm.directSecret")}
          </button>
          <button
            type="button"
            className={
              sourceMode === "ref" ? "seg-btn seg-btn-active" : "seg-btn"
            }
            aria-pressed={sourceMode === "ref"}
            disabled={pending}
            onClick={() => setSourceMode("ref")}
          >
            {t("credentialForm.secretReference")}
          </button>
        </div>
      )}
      {sourceMode === "secret" ? (
        <label>
          <span>{t("credentialForm.newSecret")}</span>
          <input
            name="Secret?"
            type="password"
            required
            autoComplete="off"
            placeholder="sk-…"
            readOnly={pending}
          />
        </label>
      ) : (
        <label>
          <span>{t("credentialForm.secretReference")}</span>
          <input
            name="Ref?"
            type="text"
            required
            spellCheck={false}
            placeholder="team-inference"
            readOnly={pending}
          />
        </label>
      )}
      <details className="raw-details">
        <summary>{t("credentialForm.optionalAccountQuotaGroupAnd")}</summary>
        <div className="section-stack">
          <div className="form-grid-2">
            {!rotation && (
              <Input
                field={["Account?", "field.upstreamAccount"]}
                initial={initial?.["Account?"]}
                pending={pending}
              />
            )}
            {rotation?.account !== undefined && (
              <label>
                <span>{t("field.upstreamAccount")}</span>
                <input
                  value={rotation.account}
                  placeholder={t("config.none")}
                  readOnly
                />
              </label>
            )}
            <Input
              field={["QuotaGroup?", "field.sharedQuotaGroup"]}
              initial={initial?.["QuotaGroup?"]}
              pending={pending}
            />
          </div>
          <Input
            field={["Users?", "field.allowedUserIdsCommaSeparated", "list"]}
            initial={initial?.["Users?"]}
            pending={pending}
          />
          <Input
            field={["Keys?", "field.allowedVirtualKeyIdsComma", "list"]}
            initial={initial?.["Keys?"]}
            pending={pending}
          />
          <Input
            field={["Models?", "field.allowedModelsCommaSeparated", "list"]}
            initial={initial?.["Models?"]}
            pending={pending}
          />
        </div>
      </details>
      {initial?.OwnAccount && <OwnAccountCheck disabled={pending} />}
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
        <button className="primary" disabled={pending || blocked}>
          {t("credentialForm.saveProviderKey")}
        </button>
      </div>
    </form>
  );
}

function RowInspector({
  row,
  page,
  virtualKeys,
  providerKeys,
  permissions,
  onOpen,
}: {
  row: Values;
  page: Page;
  virtualKeys?: readonly Values[];
  providerKeys?: readonly Values[];
  permissions: string[];
  onOpen: (view: DialogView) => void;
}) {
  const root = useRef<HTMLDivElement>(null);
  const focusedControl = useRef<HTMLElement | null>(null);
  const keys = page === "Virtual keys" ? (virtualKeys ?? [row]) : [];
  const byId = virtualKeysById(keys);
  const key = byId.get(String(row.ID ?? ""));
  // Provider keys have no ID. The provider and the key name identify a row, as
  // in the Provider keys table.
  const credential =
    page === "Provider keys"
      ? providerKeys?.find(
          (candidate) =>
            String(candidate.Provider ?? "") === String(row.Provider ?? "") &&
            String(candidate.Name ?? "") === String(row.Name ?? ""),
        )
      : undefined;
  const staleCredential =
    page === "Provider keys" && providerKeys !== undefined && !credential;
  const keyTime = useVirtualKeyClock(keys);
  useLayoutEffect(() => {
    const rootNode = root.current;
    const previous = focusedControl.current;
    if (!rootNode || !previous || previous.isConnected) return;
    focusedControl.current = null;
    const dialog = rootNode.closest("dialog");
    if (!dialog?.open) return;
    const active = document.activeElement;
    // Focus may have moved to a surviving control outside the inspector, such
    // as the dialog close button, before the tracked control disappeared.
    if (
      active instanceof HTMLElement &&
      active !== dialog &&
      dialog.contains(active)
    )
      return;
    // The focused control disappeared after a deadline or refresh. Keep focus
    // inside the open dialog instead of letting it fall to the document body.
    const target =
      rootNode.querySelector<HTMLElement>(
        "button:not([disabled]), a[href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), summary",
      ) ?? dialog.querySelector<HTMLElement>("button");
    target?.focus();
  });
  const activePrimary = isActivePrimaryKey(key, byId, keyTime);
  const inspected = key ?? credential ?? row;
  const safe = redactValue(inspected);
  const scalars = Object.entries(safe).filter(
    ([, v]) => v === null || typeof v !== "object",
  );
  const versions =
    page === "Virtual keys" ? asArray<Values>(safe.Versions) : [];

  return (
    <div
      ref={root}
      className="section-stack"
      onFocusCapture={(event) => {
        if (event.target instanceof HTMLElement)
          focusedControl.current = event.target;
      }}
    >
      {staleCredential && (
        <p className="notice notice-warning" role="status">
          {t("providerKeys.staleSnapshot")}
        </p>
      )}
      {page === "Virtual keys" && (
        <div className="row">
          {keyActions
            .filter(
              ({ action, requiresActivePrimary }) =>
                (!requiresActivePrimary || activePrimary) &&
                canOperate(action, permissions),
            )
            .map(({ action }) => (
              <button
                key={action}
                type="button"
                className={
                  destructiveMethods.has(action)
                    ? "danger-subtle small"
                    : "small"
                }
                onClick={() =>
                  onOpen({
                    action,
                    initial: {
                      KeyID: String(row.ID ?? ""),
                      "Key?": String(row.ID ?? ""),
                    },
                  })
                }
              >
                {t(operations[action].title)}
              </button>
            ))}
        </div>
      )}
      {scalars.length > 0 && (
        <dl className="kv-grid">
          {scalars.map(([k, v]) => (
            <div className="kv-item" key={k}>
              <dt>{k}</dt>
              <dd>{formatCell(k, v)}</dd>
            </div>
          ))}
        </dl>
      )}
      {versions.length > 0 && (
        <div className="section-stack">
          <h3>{t("dialog.keyVersions", { count: versions.length })}</h3>
          <div className="version-list">
            {versions.map((ver, idx) => {
              const verId = String(ver.ID ?? idx);
              const active = isKeyVersionActive(ver, keyTime);
              return (
                <div className="version-row" key={verId}>
                  <span className="cell-mono">{verId}</span>
                  <div className="row">
                    <Badge tone={active ? BadgeTone.Success : BadgeTone.Danger}>
                      {active ? t("common.active") : t("common.revoked")}
                    </Badge>
                    {active && canOperate("key.revoke", permissions) && (
                      <button
                        type="button"
                        className="danger-subtle small"
                        aria-label={`${t("dialog.revokeVersion")} ${verId}`}
                        onClick={() =>
                          onOpen({
                            action: "key.revoke",
                            initial: {
                              KeyID: String(row.ID ?? ""),
                              "VersionID?": verId,
                            },
                          })
                        }
                      >
                        {t("dialog.revokeVersion")}
                      </button>
                    )}
                  </div>
                </div>
              );
            })}
          </div>
        </div>
      )}
      <RawJsonDetails value={inspected} summary={t("dialog.viewRawJson")} />
    </div>
  );
}

// The fields of a provider row that define the provider. The observed model
// health changes on refresh without changing the provider itself.
function providerDefinition(row: Values): Values {
  return {
    Name: String(row.Name ?? ""),
    BaseURL: String(row.BaseURL ?? ""),
    Mock: Boolean(row.Mock),
    Local: Boolean(row.Local),
    RequiresKey: Boolean(row.RequiresKey),
    Steps: asArray(row.Steps),
    Limits: asRecord(row.Limits),
    Operations: asArray(row.Operations),
    Auth: row.Auth ?? "",
    SessionHeader: row.SessionHeader ?? "",
    ForwardUserAgent: Boolean(row.ForwardUserAgent),
  };
}

function needsRefresh(method: Method) {
  return (
    method === "config.apply" ||
    (operations[method].permission !== "view" &&
      ![
        "run.get",
        "estimate",
        "simulate",
        "request.get",
        "policy.get",
        "monitor.get",
        "session.list",
        "catalog.search",
      ].includes(method))
  );
}

function canCommit(method: Method, params: Values) {
  return (
    needsRefresh(method) &&
    method !== "playground" &&
    method !== "config.preview" &&
    method !== "config.import" &&
    method !== "backup.create" &&
    !confirmationAction(method, params)
  );
}

function oneTime(method: Method) {
  return [
    "key.issue",
    "key.derive",
    "key.rotate",
    "invite",
    "recover",
    "service.create",
  ].includes(method);
}

function creationTitle(method: Method) {
  if (method === "team.create") return "access.teamCreated";
  if (method === "workspace.create") return "access.workspaceCreated";
}

function title(view: DialogView) {
  if ("row" in view)
    return String(view.row.Name || view.row.ID || pageLabel(view.page));
  if ("action" in view)
    return view.initial?.Title ?? t(operations[view.action].title);
  const created = creationTitle(view.method);
  if (created) return t(created);
  if (oneTime(view.method)) return t("dialog.copyYourTokenNow");
  return view.method === "config.apply" || view.applied
    ? t("dialog.result")
    : t(operations[view.method].title);
}

interface Props {
  view: DialogView;
  session: Session;
  directory: Directory;
  directoryFresh: boolean;
  workspaceUnavailable?: boolean;
  virtualKeys?: readonly Values[];
  // The aliases that exist, when the page lists them.
  aliases?: readonly Values[];
  // The provider keys that exist, when the page lists them. An open row
  // inspector resolves its Provider keys row from this list.
  providerKeys?: readonly Values[];
  // The catalog models that exist, when the page lists them. Edit opens from
  // this list, and model.set can also create an absent model.
  models?: readonly Values[];
  // The providers that exist, when the page lists them. Delete opens from this
  // list and stays bound to the opened definition.
  providers?: readonly Values[];
  // The accounts that exist, when the page lists them. Connect account
  // rechecks the entered name against this list after a refresh.
  accounts?: readonly Values[];
  permissions: string[];
  onOpen: (view: DialogView) => void;
  onClose: () => void;
  onRefresh: (created?: ReturnType<typeof creationTitle>) => void;
  refreshProblem?: string;
  onReset: (message?: string) => void;
}

interface PendingOperation {
  controller: AbortController;
  blocksDismissal: boolean;
}

export function OperationDialog({
  view,
  session,
  directory,
  directoryFresh,
  workspaceUnavailable,
  virtualKeys,
  aliases,
  providerKeys,
  models,
  providers,
  accounts,
  permissions,
  onOpen,
  onClose,
  onRefresh,
  refreshProblem,
  onReset,
}: Props) {
  const dialog = useRef<HTMLDialogElement>(null);
  const active = useRef<PendingOperation | null>(null);
  const noticeAlert = useRef<HTMLParagraphElement>(null);
  const pendingStatus = useRef<HTMLParagraphElement>(null);
  const restoreFocus = useRef<{ control: HTMLElement | null } | null>(null);
  const opener = useRef<HTMLElement | null>(null);
  const noticeId = useId();
  const [notice, setNotice] = useState<string | ManagementError>("");
  const [noticeField, setNoticeField] = useState("");
  const [noticeReference, setNoticeReference] = useState("");
  const [feedbackAttempt, setFeedbackAttempt] = useState(0);
  const [selectedScopeParent, setSelectedScopeParent] = useState("");
  const [pendingOperation, setPendingOperation] =
    useState<PendingOperation | null>(null);
  const pending = pendingOperation !== null;
  const confirmation = "result" in view && view.confirmation;
  // Row-scoped key forms keep the target key ID fixed, so the lifecycle
  // check and the submitted request always refer to the same key.
  const targetKeyId =
    "action" in view && requiresActivePrimary(view.action)
      ? String(view.initial?.KeyID ?? view.initial?.["Key?"] ?? "")
      : "";
  const targetKeys = targetKeyId
    ? (virtualKeys ?? noVirtualKeys)
    : noVirtualKeys;
  const targetByID = virtualKeysById(targetKeys);
  const keyTime = useVirtualKeyClock(targetKeys);
  const targetKey = targetKeyId ? targetByID.get(targetKeyId) : undefined;
  const targetStatus = targetKey
    ? virtualKeyStatus(targetKey, targetByID, keyTime)
    : undefined;
  // The row removes these actions when its primary key becomes inactive, so an
  // already open form must stop offering the same operation.
  const inactivePrimary =
    targetKey !== undefined &&
    !isActivePrimaryKey(targetKey, targetByID, keyTime);
  // Only **Edit** of a catalog model prefills model.set.
  const editsModel =
    "action" in view && view.action === "model.set" && Boolean(view.initial);
  // Edit stays bound to its catalog model. model.set also creates an absent
  // model, so a refresh that removes the target must block the submission.
  const editProvider = editsModel ? String(view.initial?.Provider ?? "") : "";
  const editModelID = editsModel ? String(view.initial?.ID ?? "") : "";
  const editTargetMissing =
    editsModel &&
    models !== undefined &&
    !models.some(
      (row) =>
        String(row.Provider ?? "") === editProvider &&
        String(row.ID ?? "") === editModelID,
    );
  // Revoke opens from a listed provider key. Keep its fixed name in the
  // current list so a delayed refresh cannot leave a stale confirmation.
  const revokeName =
    "action" in view && view.action === "credential.revoke"
      ? String(view.initial?.Name ?? "")
      : "";
  const revokeTargetMissing =
    Boolean(revokeName) &&
    providerKeys !== undefined &&
    !providerKeys.some((row) => String(row.Name ?? "") === revokeName);
  // Delete opens from a listed provider, and provider.delete submits only its
  // name. Keep the opened definition so a refresh that replaces or removes the
  // provider under the same name cannot leave the earlier confirmation valid.
  const deleteProvider =
    "action" in view && view.action === "provider.delete"
      ? view.provider
      : undefined;
  const providerChanged =
    deleteProvider !== undefined &&
    providers !== undefined &&
    !providers.some(
      (row) =>
        String(row.Name ?? "") === String(deleteProvider.Name ?? "") &&
        sameValue(providerDefinition(row), providerDefinition(deleteProvider)),
    );
  const scopeParentField =
    "action" in view
      ? view.action === "team.create"
        ? "Organization"
        : view.action === "workspace.create"
          ? "Team"
          : undefined
      : undefined;
  const scopeParentLocked = Boolean(
    scopeParentField &&
    "action" in view &&
    view.locked?.includes(scopeParentField),
  );
  const scopeParentChoices = useMemo(() => {
    if (!scopeParentField || scopeParentLocked) return undefined;
    const scopes =
      scopeParentField === "Organization"
        ? (directory.Organizations ?? [])
        : (directory.Teams ?? []);
    return scopes
      .filter((scope) => directory.Permissions?.[scope.ID]?.includes("manage"))
      .map(({ ID, Name }) => ({
        value: ID,
        label: `${Name || ID} · ${ID}`,
      }));
  }, [directory, scopeParentField, scopeParentLocked]);

  const untouchedDates = useRef<Record<string, string>>({});
  useLayoutEffect(() => {
    untouchedDates.current = "action" in view ? { ...view.initialDates } : {};
  }, [view]);

  useLayoutEffect(() => {
    setSelectedScopeParent(
      scopeParentField && "action" in view
        ? (view.initial?.[scopeParentField] ?? "")
        : "",
    );
  }, [view]);

  useLayoutEffect(() => {
    if (!scopeParentChoices) return;
    setSelectedScopeParent((current) =>
      scopeParentChoices.some((choice) => choice.value === current)
        ? current
        : "",
    );
  }, [scopeParentChoices]);

  const scopeParentValue =
    "action" in view && scopeParentLocked && scopeParentField
      ? String(view.initial?.[scopeParentField] ?? "")
      : selectedScopeParent;
  const scopeParentListed = Boolean(
    scopeParentValue &&
    (scopeParentField === "Organization"
      ? directory.Organizations
      : directory.Teams
    )?.some(({ ID }) => ID === scopeParentValue),
  );
  const scopeParentAllowed = Boolean(
    scopeParentListed &&
    directory.Permissions?.[scopeParentValue]?.includes("manage"),
  );
  const scopeParentValid = !scopeParentField
    ? true
    : scopeParentLocked
      ? scopeParentAllowed
      : Boolean(
          selectedScopeParent &&
          scopeParentChoices?.some(
            (choice) => choice.value === selectedScopeParent,
          ),
        );
  const scopeParentNotice =
    scopeParentField && scopeParentLocked && !scopeParentValid
      ? t(
          scopeParentField === "Organization"
            ? "dialog.organizationUnavailable"
            : "dialog.teamUnavailable",
        )
      : "";

  useLayoutEffect(() => {
    const node = dialog.current!;
    const focused = document.activeElement;
    // Return keyboard focus to the control that opened the dialog. Native
    // dialog restoration can miss a control that changed state while the
    // dialog opened, so keep the reference and restore it here.
    opener.current =
      focused instanceof HTMLElement &&
      focused !== document.body &&
      !node.contains(focused)
        ? focused
        : null;
    node.showModal();
    return () => {
      active.current?.controller.abort();
      node.close();
      const target = opener.current;
      opener.current = null;
      if (target?.isConnected) target.focus({ preventScroll: true });
    };
  }, []);

  useLayoutEffect(() => {
    setNotice(("action" in view && view.initialNotice) || "");
    setNoticeField("");
    setNoticeReference("");
    const target = dialog.current?.querySelector<HTMLElement>(
      "form input:not([readonly]), form select, form textarea, form button.primary, form button.danger, #confirm",
    );
    (target ?? dialog.current?.querySelector("button"))?.focus();
  }, [view]);

  const aliasDialog = "action" in view && view.action === "alias.set";
  // The alias form can be taller than the dialog. Reveal a rejected server
  // submission instead of leaving its alert below the route list.
  useLayoutEffect(() => {
    if (!aliasDialog || !notice || pendingOperation) return;
    const target = noticeAlert.current;
    if (!target) return;
    target.focus({ preventScroll: true });
    target.scrollIntoView?.({ block: "nearest" });
  }, [aliasDialog, notice, pendingOperation]);

  const accessCreationDialog =
    "action" in view && isAccessCreation(view.action);
  // Access creation forms can be taller than a short dialog. Submitting from
  // the Name field keeps focus there, so bring the pending status, validation
  // warning or request failure into view instead of leaving it clipped below.
  useLayoutEffect(() => {
    if (!accessCreationDialog) return;
    const target = pending ? pendingStatus.current : noticeAlert.current;
    target?.scrollIntoView?.({ block: "nearest" });
  }, [accessCreationDialog, pending, notice, feedbackAttempt]);

  // Disabling the focused submit button during a request drops focus to the
  // document body in a browser. Keep focus on the pending status instead, then
  // after a failure return it to the last usable control before the submit
  // button so the next Tab reaches the submit button again.
  useLayoutEffect(() => {
    const node = dialog.current;
    if (!node?.open) return;
    const activeElement = document.activeElement;
    const activeUsable =
      activeElement instanceof HTMLElement &&
      activeElement.isConnected &&
      activeElement !== document.body &&
      node.contains(activeElement) &&
      !activeElement.matches(":disabled");
    if (pending) {
      if (activeUsable) return;
      pendingStatus.current?.focus({ preventScroll: true });
      return;
    }
    const restore = restoreFocus.current;
    if (!restore) return;
    restoreFocus.current = null;
    if (activeUsable) return;
    const target = lastUsableControlBefore(node, restore.control) ?? node;
    target.focus({ preventScroll: true });
  }, [pending]);

  async function perform(method: Method, params: Values) {
    if (active.current || workspaceUnavailable) return;
    const controller = new AbortController();
    const request = { controller, blocksDismissal: canCommit(method, params) };
    active.current = request;
    const focused = document.activeElement;
    restoreFocus.current = {
      control:
        focused instanceof HTMLElement &&
        dialog.current?.contains(focused) &&
        !focused.matches(":disabled")
          ? focused
          : null,
    };
    setPendingOperation(request);
    setNotice("");
    setNoticeField("");
    setNoticeReference("");
    try {
      const result = await execute(session, method, params, controller.signal);
      if (controller.signal.aborted) return;
      restoreFocus.current = null;
      if (method === "session.revoke" && params.ID === session.ID)
        return onReset();
      if ("action" in view) view.onSuccess?.(params);
      const apply = confirmationAction(method, params);
      const token = asRecord(result.data).Confirmation;
      // Retain the exact preview input only until the operator confirms or closes.
      const next: Confirmation | undefined =
        apply &&
        permissions.includes("manage_keys") &&
        typeof token === "string"
          ? { method: apply, params: { ...params, Confirmation: token } }
          : undefined;
      const applied = Boolean(params.Confirmation);
      onOpen({ method, result, confirmation: next, applied });
      if (!next && needsRefresh(method)) onRefresh(creationTitle(method));
    } catch (error) {
      if (controller.signal.aborted) return;
      if (error instanceof ManagementError && error.code === "unauthenticated")
        onReset(friendly(error));
      else {
        const failure =
          error instanceof ManagementError ? error : friendly(error);
        setNotice(failure);
        if (
          "action" in view &&
          (!(error instanceof ManagementError) || error.resultUnverified)
        )
          view.onUnverified?.(params, failure);
        setNoticeField(
          error instanceof ManagementError
            ? (error.field?.replace(/^\//, "") ?? "")
            : "",
        );
      }
    } finally {
      active.current = null;
      if (!controller.signal.aborted) {
        const node = dialog.current;
        // The reply can settle after a native dismissal has closed the dialog
        // but before the browser delivers its close event.
        if (request.blocksDismissal && node && !node.open) node.showModal();
        setPendingOperation(null);
      }
    }
  }

  function submit(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault();
    if (
      pending ||
      workspaceUnavailable ||
      inactivePrimary ||
      revokeTargetMissing ||
      providerChanged ||
      editTargetMissing ||
      !("action" in view)
    )
      return;
    const op = operationFor(view.action);
    const formElement = event.currentTarget;
    if (isAccessCreation(view.action))
      setFeedbackAttempt((attempt) => attempt + 1);
    try {
      const form = new FormData(formElement);
      // A datetime-local field cannot identify which occurrence of a repeated
      // hour it displays. Use the original instant until that field changes.
      for (const [field, instant] of Object.entries(untouchedDates.current)) {
        if (instant) form.set(field, instant);
      }
      if (
        view.action === "provider.delete" ||
        view.action === "credential.revoke"
      ) {
        form.set("Name", view.initial?.Name ?? "");
      }
      const params = inputFor(
        op,
        form,
        view.action === "model.set" ? view.initial : undefined,
        view.initialInstants ?? view.initialDates,
      );
      if (view.action === "team.create" || view.action === "workspace.create") {
        const parent = String(params.Organization ?? params.Team ?? "");
        if (
          !directoryFresh ||
          !scopeParentValid ||
          !canAccess(view.action, directory) ||
          !directory.Permissions?.[parent]?.includes("manage") ||
          !(
            view.action === "team.create"
              ? directory.Organizations
              : directory.Teams
          )?.some(({ ID }) => ID === parent)
        ) {
          if (!scopeParentNotice) {
            setNotice(t("form.accessDeniedAskAWorkspace"));
            setNoticeField("");
          }
          return;
        }
      }
      void perform(
        op.action ?? view.action,
        view.action === "model.set" && view.initial
          ? changedModel(params, view.initial, form)
          : view.action === "provider.set" && view.initial?.Connection
            ? presetProvider(params, view.initial)
            : params,
      );
    } catch (error) {
      setNotice(
        error instanceof Error ? error.message : t("dialog.checkYourInput"),
      );
      setNoticeField(error instanceof FormInputError ? error.field : "");
      focusInvalidField(formElement, error);
    }
  }

  // A name error describes the submitted value. Clear it once an edited
  // team or workspace name fits the server limit, and keep any request
  // reference from the failed submission visible separately.
  function editField(field: string, value: string) {
    if (
      pending ||
      !("action" in view) ||
      (view.action !== "team.create" && view.action !== "workspace.create") ||
      field !== "Name" ||
      noticeField !== field ||
      !notice
    )
      return;
    const name = value.trim();
    if (!name || new TextEncoder().encode(name).length > 128) return;
    if (notice instanceof ManagementError && notice.requestId)
      setNoticeReference(notice.requestId);
    setNotice("");
    setNoticeField("");
  }

  const inactiveNotice =
    inactivePrimary && "action" in view ? (
      <p className="notice notice-warning" role="alert">
        {t("dialog.keyActionUnavailable", {
          status:
            targetStatus === VirtualKeyStatus.Expired
              ? t("keys.expired")
              : targetStatus === VirtualKeyStatus.Revoked
                ? t("common.revoked")
                : targetStatus === VirtualKeyStatus.ParentUnavailable
                  ? t("keys.parentUnavailable")
                  : t("dialog.unavailable"),
          action: t(operations[view.action].title),
        })}
      </p>
    ) : null;

  const revokeUnavailableNotice = revokeTargetMissing ? (
    <p className="notice notice-warning" role="alert">
      {t("dialog.providerKeyUnavailable")}
    </p>
  ) : null;

  const providerChangedNotice = providerChanged ? (
    <p className="notice notice-warning" role="alert">
      {t("dialog.providerChanged")}
    </p>
  ) : null;

  const modelUnavailableNotice = editTargetMissing ? (
    <p className="notice notice-warning" role="alert">
      {t("dialog.modelUnavailable")}
    </p>
  ) : null;

  const scopeParentUnavailableNotice = scopeParentNotice ? (
    <p className="notice notice-warning" role="alert">
      {scopeParentNotice}
    </p>
  ) : null;

  const workspaceUnavailableNotice = workspaceUnavailable ? (
    <p className="notice notice-warning" role="alert">
      {t("dialog.workspaceUnavailable")}
    </p>
  ) : null;

  const statusFeedback = pending ? (
    <p
      ref={pendingStatus}
      className="notice notice-info"
      role="status"
      tabIndex={-1}
    >
      {t("dialog.waitingForAResponse")}
    </p>
  ) : inactiveNotice ||
    scopeParentUnavailableNotice ||
    revokeUnavailableNotice ||
    providerChangedNotice ||
    workspaceUnavailableNotice ||
    modelUnavailableNotice ||
    notice ||
    noticeReference ? (
    <>
      {inactiveNotice}
      {scopeParentUnavailableNotice}
      {revokeUnavailableNotice}
      {providerChangedNotice}
      {workspaceUnavailableNotice}
      {modelUnavailableNotice}
      {notice && (
        <p
          ref={noticeAlert}
          id={noticeId}
          className="notice"
          role="alert"
          tabIndex={-1}
        >
          {typeof notice === "string" ? notice : notice.message}
        </p>
      )}
      {noticeReference && (
        <p className="dialog-help">
          {t("dialog.requestId", { id: noticeReference })}
        </p>
      )}
    </>
  ) : null;

  return (
    <dialog
      ref={dialog}
      className={isWide(view) ? "dialog-wide" : undefined}
      aria-labelledby="modal-title"
      onCancel={(event) => {
        if (active.current?.blocksDismissal) event.preventDefault();
      }}
      onClose={(event) => {
        const node = event.currentTarget;
        if (node.open) return;
        // Repeated Escape can bypass a canceled native dismiss. Reopen until
        // supported browsers consistently respect the cancel event.
        if (active.current?.blocksDismissal) node.showModal();
        else onClose();
      }}
    >
      <div className="dialog-header">
        <h2 id="modal-title">{title(view)}</h2>
        <button
          id="close"
          type="button"
          className="ghost small"
          aria-label={t("dialog.close")}
          disabled={pendingOperation?.blocksDismissal}
          onClick={() => dialog.current?.close()}
        >
          <svg className="icon" viewBox="0 0 24 24" aria-hidden="true">
            <path d="M18 6 6 18M6 6l12 12" />
          </svg>
        </button>
      </div>
      <div id="modal-body">
        {"row" in view && (
          <RowInspector
            row={view.row}
            page={view.page}
            virtualKeys={virtualKeys}
            providerKeys={providerKeys}
            permissions={permissions}
            onOpen={onOpen}
          />
        )}
        {"action" in view &&
          (view.action === "alias.set" ? (
            <AliasRouteBuilder
              initial={view.initial}
              aliases={aliases}
              pending={pending}
              blocked={workspaceUnavailable}
              statusFeedback={statusFeedback}
              validationField={
                notice instanceof ManagementError ? notice.field : undefined
              }
              onCancel={() => dialog.current?.close()}
              onSubmitParams={(params) => void perform("alias.set", params)}
            />
          ) : view.action === "credential.set" ? (
            <CredentialForm
              initial={view.initial}
              rotation={view.credentialRotation}
              pending={pending}
              blocked={workspaceUnavailable}
              statusFeedback={statusFeedback}
              onCancel={() => dialog.current?.close()}
              onSubmitParams={(params) =>
                void perform("credential.set", params)
              }
            />
          ) : view.action === "account.connect" ? (
            <ConnectAccountForm
              session={session}
              accounts={accounts}
              initial={view.initial}
              pending={pending}
              blocked={workspaceUnavailable}
              statusFeedback={statusFeedback}
              onCancel={() => dialog.current?.close()}
              onSubmitParams={(params) =>
                void perform("account.connect", params)
              }
            />
          ) : view.action === "pool.set" ? (
            <PoolForm
              initial={view.initial}
              pending={pending}
              blocked={workspaceUnavailable}
              statusFeedback={statusFeedback}
              onCancel={() => dialog.current?.close()}
              onSubmitParams={(params) => void perform("pool.set", params)}
              onDelete={
                canOperate("pool.delete", permissions)
                  ? (Name) =>
                      onOpen({ action: "pool.delete", initial: { Name } })
                  : undefined
              }
            />
          ) : view.action === "policy.set" ? (
            <PolicyForm
              session={session}
              initial={view.initial}
              pending={pending}
              blocked={workspaceUnavailable}
              statusFeedback={statusFeedback}
              onTargetChange={() => {
                setNotice("");
                setNoticeField("");
                setNoticeReference("");
              }}
              onCancel={() => dialog.current?.close()}
              onSubmitParams={(params) => void perform("policy.set", params)}
            />
          ) : (
            <form
              key={view.action}
              onChange={(event) => {
                if (event.target instanceof HTMLInputElement) {
                  delete untouchedDates.current[event.target.name];
                }
              }}
              autoComplete="off"
              noValidate
              onSubmit={submit}
            >
              {editsModel ? (
                <p className="dialog-help">{t("action.modelEditHelp")}</p>
              ) : (
                helpOf(view.action) && (
                  <p className="dialog-help">{helpOf(view.action)}</p>
                )
              )}
              {view.action === "workspace.create" && scopeParentValue && (
                <p className="dialog-help dialog-target-team">
                  {t("access.team", {
                    name: teamTargetLabel(directory, scopeParentValue),
                  })}
                </p>
              )}
              {operationFor(view.action).fields.map((field) => {
                const fieldError =
                  Boolean(notice) && noticeField === field[0]
                    ? {
                        id: noticeId,
                        message:
                          typeof notice === "string" ? notice : notice.message,
                      }
                    : undefined;
                return (
                  <Input
                    key={field[0]}
                    field={field}
                    initial={
                      view.initialDates?.[field[0]]
                        ? dateTimeInputValue(view.initialDates[field[0]], {
                            seconds: true,
                          })
                        : view.initial?.[field[0]]
                    }
                    choices={
                      field[0] === scopeParentField && scopeParentChoices
                        ? scopeParentChoices
                        : view.choices?.[field[0]]
                    }
                    selectedValue={
                      field[0] === scopeParentField && scopeParentChoices
                        ? selectedScopeParent
                        : undefined
                    }
                    onSelectedValueChange={
                      field[0] === scopeParentField && scopeParentChoices
                        ? (value) => {
                            if (!pending) setSelectedScopeParent(value);
                          }
                        : undefined
                    }
                    onEdit={(value) => editField(field[0], value)}
                    readOnly={
                      (editsModel && modelIdentity.includes(field[0])) ||
                      ((view.action === "provider.delete" ||
                        view.action === "credential.revoke") &&
                        field[0] === "Name") ||
                      (field[0] === "KeyID" && Boolean(targetKeyId)) ||
                      view.locked?.includes(field[0])
                    }
                    pending={pending}
                    invalid={Boolean(fieldError)}
                    errorId={fieldError?.id}
                    errorMessage={fieldError?.message}
                  />
                );
              })}
              {statusFeedback}
              <div className="dialog-footer">
                <button
                  type="button"
                  className="secondary"
                  disabled={pending}
                  onClick={() => dialog.current?.close()}
                >
                  {t("common.cancel")}
                </button>
                <button
                  className={
                    destructiveMethods.has(view.action) ? "danger" : "primary"
                  }
                  disabled={
                    pending ||
                    workspaceUnavailable ||
                    inactivePrimary ||
                    revokeTargetMissing ||
                    providerChanged ||
                    editTargetMissing ||
                    !scopeParentValid
                  }
                >
                  {t(operations[view.action].title)}
                </button>
              </div>
            </form>
          ))}
        {"result" in view && (
          <>
            <div className="result-meta">
              <Badge mono>
                {t("dialog.requestId", {
                  id: view.result.id || t("dialog.unavailable"),
                })}
              </Badge>
            </div>
            {refreshProblem && creationTitle(view.method) && (
              <p className="notice" role="alert">
                {refreshProblem}
              </p>
            )}
            <ResultContent
              method={view.method}
              data={view.result.data}
              oneTime={oneTime(view.method)}
              inspect={
                canOperate("request.get", permissions)
                  ? (ID) => onOpen({ action: "request.get", initial: { ID } })
                  : undefined
              }
            />
            {statusFeedback}
            {confirmation && (
              <div className="dialog-footer">
                <button
                  type="button"
                  className="secondary"
                  disabled={pending}
                  onClick={() => dialog.current?.close()}
                >
                  {t("common.cancel")}
                </button>
                <button
                  id="confirm"
                  type="button"
                  className="primary"
                  disabled={pending || workspaceUnavailable}
                  onClick={() =>
                    perform(confirmation.method, confirmation.params)
                  }
                >
                  {t(confirmLabels[confirmation.method])}
                </button>
              </div>
            )}
          </>
        )}
      </div>
    </dialog>
  );
}
