// SPDX-License-Identifier: Apache-2.0
import {
  Badge,
  BadgeTone,
  CopyState,
  EmptyState,
  formatDateTime,
  formatMicroUSD,
  formatNumber,
  formatRelativeTime,
  useCopyState,
} from "@apps/gateway/embed";
import { clone } from "@bufbuild/protobuf";
import { createClient } from "@connectrpc/connect";
import {
  useInfiniteQuery,
  useQuery,
  useTransport,
} from "@connectrpc/connect-query";
import {
  CloudService,
  type Installation,
  type InstallationCredentials,
  InstallationSchema,
} from "@delino/gateway-protos/v1/cloud_pb";
import { shortIdText } from "delino-ui/short-id";
import {
  type ReactNode,
  type SubmitEvent,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { errorMessage } from "./api.ts";
import { type MessageKey, type Translate, useI18n } from "./i18n.tsx";
import styles from "./installations.css?inline";

/** One page of `GetInstallation` holds at most this many usage hours. */
const USAGE_PAGE = 168;

/** The largest policy that the API accepts, in UTF-8 bytes. */
const POLICY_LIMIT = 2 << 20;

/** The longest installation name that the API accepts, in UTF-8 bytes. */
const NAME_LIMIT = 128;
/**
 * The characters that the API trims from the edges of an installation name,
 * matching Go's `strings.TrimSpace` and `unicode.IsSpace`. JavaScript's `trim`
 * differs: it trims U+FEFF but not U+0085 (NEL).
 */
const NAME_SPACE =
  "\\t\\n\\v\\f\\r \\u0085\\u00a0\\u1680\\u2000-\\u200a\\u2028\\u2029\\u202f\\u205f\\u3000";
const NAME_EDGE_SPACE = new RegExp(`^[${NAME_SPACE}]+|[${NAME_SPACE}]+$`, "g");
/** Matches an installation name with at least one character the API keeps. */
const NAME_PATTERN = `[\\s\\S]*[^${NAME_SPACE}][\\s\\S]*`;
const MAX_DATE_SECONDS = 8_640_000_000_000n;

enum DialogKind {
  Register = "register",
  Details = "details",
  Publish = "publish",
  Rotate = "rotate",
  Revoke = "revoke",
  Credentials = "credentials",
}

type DialogState =
  | { kind: DialogKind.Register; failed?: RegistrationFailure }
  | {
      kind:
        | DialogKind.Details
        | DialogKind.Publish
        | DialogKind.Rotate
        | DialogKind.Revoke;
      installation: Installation;
      /** The installation label shown in the list, including its ID when needed. */
      label: string;
    }
  | { kind: DialogKind.Credentials; credentials: InstallationCredentials };

type DialogEntry = {
  key: number;
  state: DialogState;
};

type RegistrationFailure = {
  /** The input of the rejected form, kept for correction. */
  input: string;
  /** The rejection, kept instead of its text to follow language changes. */
  error: unknown;
};

function fromUnix(seconds: bigint): string | undefined {
  return seconds === 0n ||
    seconds < -MAX_DATE_SECONDS ||
    seconds > MAX_DATE_SECONDS
    ? undefined
    : new Date(Number(seconds) * 1000).toISOString();
}

function formatInstallationDate(seconds: bigint, t: Translate): string {
  if (seconds === 0n) return t("cloud.noneReported");
  const date = fromUnix(seconds);
  return date ? formatDateTime(date) : t("cloud.unsupportedDate");
}

function markRevoked(installation: Installation): Installation {
  const confirmed = clone(InstallationSchema, installation);
  confirmed.revoked = true;
  return confirmed;
}

/** The text that HTML renders for a label: NFC, collapsed spaces and trimmed edges. */
function renderedLabel(label: string): string {
  return label.normalize("NFC").replace(/\s+/g, " ").trim();
}

/**
 * The displayed label of each installation, keyed by installation ID. An
 * installation whose rendered name another displayed installation shares gets
 * its shortened installation ID, or its full ID when two displayed IDs shorten
 * to the same text, so rows, action names and dialog titles stay distinct. A
 * name that equals the complete generated label of another installation also
 * gets its own ID, repeating until no complete rendered label is shared. An
 * installation with a distinct label keeps its name alone.
 */
export function installationLabels(
  installations: readonly Pick<Installation, "installationId" | "name">[],
  withId: (name: string, id: string) => string,
): ReadonlyMap<string, string> {
  const shortIdCounts = new Map<string, number>();
  for (const { installationId } of installations) {
    const shortId = shortIdText(installationId);
    shortIdCounts.set(shortId, (shortIdCounts.get(shortId) ?? 0) + 1);
  }
  const idText = (installationId: string) => {
    const shortId = shortIdText(installationId);
    return shortIdCounts.get(shortId) === 1 ? shortId : installationId;
  };
  const nameCounts = new Map<string, number>();
  for (const { name } of installations) {
    const key = renderedLabel(name);
    nameCounts.set(key, (nameCounts.get(key) ?? 0) + 1);
  }
  const labeled = new Set<number>();
  const labels = installations.map(({ installationId, name }, index) => {
    if ((nameCounts.get(renderedLabel(name)) ?? 0) < 2) return name;
    labeled.add(index);
    return withId(name, idText(installationId));
  });
  for (let round = 0; round < installations.length; round += 1) {
    const counts = new Map<string, number>();
    for (const label of labels) {
      const key = renderedLabel(label);
      counts.set(key, (counts.get(key) ?? 0) + 1);
    }
    let added = false;
    for (const [index, { installationId, name }] of installations.entries()) {
      if (labeled.has(index)) continue;
      if ((counts.get(renderedLabel(labels[index]!)) ?? 0) < 2) continue;
      labeled.add(index);
      labels[index] = withId(name, idText(installationId));
      added = true;
    }
    if (!added) break;
  }
  return new Map(
    installations.map(({ installationId }, index) => [
      installationId,
      labels[index]!,
    ]),
  );
}

/** The state that the last report supports. A report can be out of date. */
export function installationState(
  { revoked, status, reportedUnix }: Installation,
  t: Translate,
  now = Date.now(),
): { label: string; tone: BadgeTone } {
  if (revoked) return { label: t("common.revoked"), tone: BadgeTone.Danger };
  if (!status || reportedUnix === 0n || status.lastSyncUnix === 0n)
    return { label: t("cloud.notConnected"), tone: BadgeTone.Neutral };
  if (Number(status.expiresUnix) * 1000 <= now)
    return { label: t("cloud.leaseExpired"), tone: BadgeTone.Warning };
  if (!status.serving)
    return { label: t("cloud.notServing"), tone: BadgeTone.Warning };
  if (status.syncFailed)
    return { label: t("cloud.servingSyncFailed"), tone: BadgeTone.Warning };
  return { label: t("cloud.serving"), tone: BadgeTone.Success };
}

/** Renders the caller again when the lease of a shown installation expires. */
function useLeaseExpiry(installations: readonly Installation[]) {
  // A browser timer can fire before `Date.now()` reaches `next`. Count the
  // fired timers instead of storing the time: React skips an update to an equal
  // value, so two early timers in one millisecond would leave no next timer.
  const [fired, setFired] = useState(0);
  const now = Date.now();
  const next = Math.min(
    ...installations
      .map(({ status }) => Number(status?.expiresUnix ?? 0n) * 1000)
      .filter((expiry) => expiry > now),
  );
  useEffect(() => {
    if (next === Infinity) return;
    // Longer delays overflow the browser timer. A lease lasts five minutes.
    const delay = Math.min(Math.max(next - Date.now(), 0), 2 ** 31 - 1);
    const timer = window.setTimeout(
      () => setFired((count) => count + 1),
      delay,
    );
    return () => window.clearTimeout(timer);
  }, [next, fired]);
}

export function InstallationsPage({
  apiOrigin,
  refreshDirectory,
}: {
  apiOrigin: string;
  refreshDirectory: () => void;
}) {
  const { lang, t } = useI18n();
  const { data, dataUpdatedAt, error, fetchStatus, refetch } = useQuery(
    CloudService.method.listInstallations,
  );
  // Revocation is confirmed by the write, so keep it when the list read fails.
  const [confirmedRevoked, setConfirmedRevoked] = useState<ReadonlySet<string>>(
    () => new Set(),
  );
  // One-time credentials stay until the user dismisses them. A reply that
  // arrives while another dialog is open waits for its turn.
  const [dialogs, setDialogs] = useState<{
    current?: DialogEntry;
    waiting: DialogEntry[];
  }>({ waiting: [] });
  // A rejection of a registration whose form was closed stays visible on the
  // page and returns with the submitted input when the form opens again.
  const [failedRegistration, setFailedRegistration] =
    useState<RegistrationFailure>();
  const nextDialogKey = useRef(0);
  // A revocation stays pending after its dialog closes, so that reopening
  // the installation cannot send a second revocation before the first settles.
  const revokingRef = useRef(new Set<string>());
  const [revoking, setRevoking] = useState<ReadonlySet<string>>(
    () => new Set(),
  );
  function beginRevocation(installationId: string): boolean {
    if (revokingRef.current.has(installationId)) return false;
    revokingRef.current.add(installationId);
    setRevoking(new Set(revokingRef.current));
    return true;
  }
  function endRevocation(installationId: string) {
    if (!revokingRef.current.delete(installationId)) return;
    setRevoking(new Set(revokingRef.current));
  }
  function refresh() {
    refreshDirectory();
    void refetch({ cancelRefetch: false });
  }
  function recordRevocation(installationId: string) {
    setConfirmedRevoked((ids) =>
      ids.has(installationId) ? ids : new Set(ids).add(installationId),
    );
    void refetch();
  }
  function showDialog(state: DialogState) {
    const entry: DialogEntry = { key: ++nextDialogKey.current, state };
    setDialogs(({ waiting }) => ({ current: entry, waiting }));
  }
  function closeDialog(key: number) {
    setDialogs(({ current, waiting }) => {
      if (current?.key !== key) return { current, waiting };
      const [next, ...rest] = waiting;
      return { current: next, waiting: rest };
    });
  }
  function showCredentials(
    sourceKey: number,
    credentials: InstallationCredentials,
  ) {
    const entry: DialogEntry = {
      key: ++nextDialogKey.current,
      state: { kind: DialogKind.Credentials, credentials },
    };
    setDialogs(({ current, waiting }) =>
      !current || current.key === sourceKey
        ? { current: entry, waiting }
        : { current, waiting: [...waiting, entry] },
    );
  }
  function openRegistration() {
    const failed = failedRegistration;
    if (failed) setFailedRegistration(undefined);
    showDialog(
      failed
        ? { kind: DialogKind.Register, failed }
        : { kind: DialogKind.Register },
    );
  }

  const installations = useMemo(
    () =>
      (data?.installations ?? []).map((installation) =>
        confirmedRevoked.has(installation.installationId) &&
        !installation.revoked
          ? markRevoked(installation)
          : installation,
      ),
    [data?.installations, confirmedRevoked],
  );
  const labels = useMemo(
    () =>
      installationLabels(installations, (name, id) =>
        t("cloud.installationWithId", { name, id }),
      ),
    [installations, t],
  );
  const currentDialog = dialogs.current;
  const currentState = currentDialog?.state;
  const dialogState =
    currentState?.kind === DialogKind.Details ||
    currentState?.kind === DialogKind.Publish
      ? {
          ...currentState,
          installation:
            installations.find(
              ({ installationId }) =>
                installationId === currentState.installation.installationId,
            ) ?? currentState.installation,
        }
      : currentState;
  useLeaseExpiry(installations);
  const refreshing = fetchStatus !== "idle";
  const stale = Boolean(error && data);
  const status = refreshing
    ? t(data ? "access.refreshing" : "cloud.loadingInstallations")
    : stale
      ? t("common.stale")
      : undefined;
  const updated = data ? new Date(dataUpdatedAt) : undefined;
  return (
    <>
      <style>{styles}</style>
      <div className="page-header">
        <div className="page-title-group">
          <h1 id="title" tabIndex={-1}>
            {t("page.installations")}
          </h1>
          <p id="description">{t("page.installationsDescription")}</p>
          {(status || updated) && (
            <div
              className={`status-pill installation-refresh-status ${
                refreshing
                  ? "status-pill-loading"
                  : stale
                    ? "status-pill-stale"
                    : ""
              }`}
              role="status"
            >
              <span className="status-dot" aria-hidden="true" />
              <span>
                {status}
                {status && updated && " · "}
                {updated && (
                  <time dateTime={updated.toISOString()}>
                    {t("workspace.updatedAt", {
                      time: updated.toLocaleTimeString(lang),
                    })}
                  </time>
                )}
              </span>
            </div>
          )}
        </div>
        <div className="page-primary-action">
          <button
            type="button"
            className="secondary"
            disabled={refreshing}
            onClick={refresh}
          >
            {t("workspace.refresh")}
          </button>
          <button type="button" className="primary" onClick={openRegistration}>
            {t("cloud.registerInstallation")}
          </button>
        </div>
      </div>
      {error && (
        <p className="notice" role="alert">
          {errorMessage(error, t)}
        </p>
      )}
      {failedRegistration && (
        <p className="notice" role="alert">
          {problemText(failedRegistration.error, t)}
        </p>
      )}
      {data && installations.length === 0 ? (
        <EmptyState
          title={t("cloud.noInstallations")}
          description={t("cloud.noInstallationsHelp")}
        />
      ) : (
        installations.length > 0 && (
          <article className="table-card installations-card">
            <div
              className="scroll"
              tabIndex={0}
              role="region"
              aria-label={t("cloud.installationsTable")}
            >
              <table className="installations-table">
                <thead>
                  <tr>
                    <th>{t("common.name")}</th>
                    <th>{t("common.status")}</th>
                    <th>{t("cloud.policy")}</th>
                    <th>{t("cloud.lastReport")}</th>
                    <th className="cell-actions">{t("common.actions")}</th>
                  </tr>
                </thead>
                <tbody>
                  {installations.map((installation) => (
                    <InstallationRow
                      key={installation.installationId}
                      installation={installation}
                      label={
                        labels.get(installation.installationId) ??
                        installation.name
                      }
                      onOpen={showDialog}
                    />
                  ))}
                </tbody>
              </table>
            </div>
          </article>
        )
      )}
      {currentDialog && dialogState && (
        <InstallationDialog
          // Remount for each step so that no input or secret carries over.
          key={currentDialog.key}
          state={dialogState}
          apiOrigin={apiOrigin}
          revoking={revoking}
          beginRevocation={beginRevocation}
          endRevocation={endRevocation}
          onShowCredentials={(credentials) =>
            showCredentials(currentDialog.key, credentials)
          }
          onClose={() => closeDialog(currentDialog.key)}
          onChanged={() => void refetch()}
          onRevoked={recordRevocation}
          onRegisterFailure={setFailedRegistration}
        />
      )}
    </>
  );
}

function InstallationRow({
  installation,
  label,
  onOpen,
}: {
  installation: Installation;
  label: string;
  onOpen: (dialog: DialogState) => void;
}) {
  const { t } = useI18n();
  const state = installationState(installation, t);
  const { version, revoked, reportedUnix } = installation;
  const action = (
    kind:
      | DialogKind.Details
      | DialogKind.Publish
      | DialogKind.Rotate
      | DialogKind.Revoke,
    actionLabel: string,
    className: string,
  ) => (
    <button
      type="button"
      className={className}
      aria-label={t("cloud.actionFor", { action: actionLabel, name: label })}
      onClick={() => onOpen({ kind, installation, label })}
    >
      {actionLabel}
    </button>
  );
  return (
    <tr className="installation-row">
      <td className="installation-cell-name" data-label={t("common.name")}>
        <div className="installation-name cell-strong">{label}</div>
      </td>
      <td className="installation-cell-status" data-label={t("common.status")}>
        <Badge tone={state.tone} dot>
          {state.label}
        </Badge>
      </td>
      <td className="installation-cell-meta" data-label={t("cloud.policy")}>
        {version === 0n ? t("cloud.notPublished") : `v${version}`}
      </td>
      <td className="installation-cell-meta" data-label={t("cloud.lastReport")}>
        {formatRelativeTime(fromUnix(reportedUnix))}
      </td>
      <td className="cell-actions installation-cell-actions">
        <div className="row row-end installation-actions">
          {action(DialogKind.Details, t("cloud.details"), "link")}
          {!revoked && (
            <>
              {action(DialogKind.Publish, t("cloud.publishPolicy"), "link")}
              {action(DialogKind.Rotate, t("common.rotate"), "link")}
              {action(
                DialogKind.Revoke,
                t("common.revoke"),
                "danger-subtle small",
              )}
            </>
          )}
        </div>
      </td>
    </tr>
  );
}

function dialogTitle(state: DialogState, t: Translate): string {
  switch (state.kind) {
    case DialogKind.Register:
      return t("cloud.registerInstallation");
    case DialogKind.Credentials:
      return t("cloud.copyCredentials");
    case DialogKind.Details:
      return state.label;
    case DialogKind.Publish:
      return t("cloud.publishPolicyTo", { name: state.label });
    case DialogKind.Rotate:
      return t("cloud.rotateCredentialsOf", { name: state.label });
    case DialogKind.Revoke:
      return t("cloud.revokeName", { name: state.label });
  }
}

function InstallationDialog({
  state,
  apiOrigin,
  revoking,
  beginRevocation,
  endRevocation,
  onShowCredentials,
  onClose,
  onChanged,
  onRevoked,
  onRegisterFailure,
}: {
  state: DialogState;
  apiOrigin: string;
  revoking: ReadonlySet<string>;
  beginRevocation: (installationId: string) => boolean;
  endRevocation: (installationId: string) => void;
  onShowCredentials: (credentials: InstallationCredentials) => void;
  onClose: () => void;
  onChanged: () => void;
  onRevoked: (installationId: string) => void;
  onRegisterFailure: (failure: RegistrationFailure) => void;
}) {
  const { t } = useI18n();
  const client = createClient(CloudService, useTransport());
  const dialog = useRef<HTMLDialogElement>(null);
  const closeButton = useRef<HTMLButtonElement>(null);
  const [publishing, setPublishing] = useState(false);
  const initialFocus = useRef<HTMLElement | null>(null);
  const focusIfUntouched = useCallback((target: HTMLElement | null) => {
    if (target && document.activeElement === initialFocus.current) {
      target.focus();
    }
  }, []);
  useLayoutEffect(() => {
    const node = dialog.current!;
    node.showModal();
    const target =
      node.querySelector<HTMLElement>(
        "#modal-body :is(input, textarea, button)",
      ) ?? closeButton.current;
    initialFocus.current = target;
    target?.focus();
    return () => node.close();
  }, []);
  const close = () => dialog.current?.close();

  // Repeated Escape can bypass a canceled native dismissal. Until browsers
  // respect cancel consistently, restore the editor even if the request
  // fails before the browser delivers the close event.
  function restorePolicyDialog() {
    const node = dialog.current;
    if (node && !node.open) node.showModal();
  }

  function body() {
    switch (state.kind) {
      case DialogKind.Register:
        return (
          <DialogForm
            submit={t("cloud.register")}
            help={t("cloud.registerHelp")}
            initialProblem={state.failed?.error}
            focusFieldAfterRejection
            onCancel={close}
            // The API returns the credentials once, so show them also when the
            // user closed this dialog before the reply.
            onSubmit={async (form) => {
              const input = String(form.get("name"));
              const name = checkName(input);
              if (name === "") return;
              try {
                const { credentials } = await client.registerInstallation({
                  name,
                });
                onChanged();
                onShowCredentials(credentials!);
              } catch (error) {
                // A closed form cannot show its rejection. Hand the reply to
                // the page so reopening keeps the input and the explanation.
                if (!dialog.current?.open) onRegisterFailure({ input, error });
                throw error;
              }
            }}
          >
            <label>
              <span>{t("common.name")}</span>
              <input
                name="name"
                defaultValue={state.failed?.input}
                required
                pattern={NAME_PATTERN}
                onChange={(event) => {
                  const name = trimName(event.currentTarget.value);
                  const tooLong =
                    new TextEncoder().encode(name).length > NAME_LIMIT;
                  event.currentTarget.setCustomValidity(
                    tooLong ? t("cloud.installationNameTooLong") : "",
                  );
                }}
                spellCheck={false}
                placeholder="edge-seoul"
              />
            </label>
          </DialogForm>
        );
      case DialogKind.Rotate:
        return (
          <DialogForm
            submit={t("cloud.rotateCredentials")}
            danger
            help={t("cloud.rotateHelp")}
            onCancel={close}
            onSubmit={async () => {
              const { credentials } = await client.rotateInstallation({
                installationId: state.installation.installationId,
              });
              onChanged();
              onShowCredentials(credentials!);
            }}
          >
            <Confirm>{t("cloud.rotateConfirm")}</Confirm>
          </DialogForm>
        );
      case DialogKind.Revoke: {
        const installationId = state.installation.installationId;
        return (
          <DialogForm
            submit={t("cloud.revokeInstallation")}
            danger
            help={t("cloud.revokeHelp")}
            pending={revoking.has(installationId)}
            onCancel={close}
            onSubmit={async () => {
              if (!beginRevocation(installationId)) return;
              try {
                await client.revokeInstallation({ installationId });
                onRevoked(installationId);
                close();
              } finally {
                endRevocation(installationId);
              }
            }}
          >
            {(pending) => (
              <Confirm disabled={pending}>{t("cloud.revokeConfirm")}</Confirm>
            )}
          </DialogForm>
        );
      }
      case DialogKind.Publish:
        return (
          <PublishPolicy
            installation={state.installation}
            onCancel={close}
            onEditorReady={focusIfUntouched}
            onPublish={async (configurationJson, expectedVersion) => {
              setPublishing(true);
              try {
                await client.publishPolicy({
                  installationId: state.installation.installationId,
                  configurationJson,
                  expectedVersion,
                });
              } catch (error) {
                restorePolicyDialog();
                setPublishing(false);
                throw error;
              }
              onChanged();
              onClose();
            }}
          />
        );
      case DialogKind.Details:
        return <Details installation={state.installation} />;
      case DialogKind.Credentials:
        return (
          <Credentials
            credentials={state.credentials}
            apiOrigin={apiOrigin}
            onDone={close}
          />
        );
    }
  }

  const wide =
    state.kind !== DialogKind.Register &&
    state.kind !== DialogKind.Rotate &&
    state.kind !== DialogKind.Revoke;
  return (
    <dialog
      ref={dialog}
      className={wide ? "dialog-wide" : undefined}
      aria-labelledby="modal-title"
      onCancel={(event) => {
        if (publishing) event.preventDefault();
      }}
      onClose={(event) => {
        if (event.currentTarget.open) return;
        if (publishing) restorePolicyDialog();
        else onClose();
      }}
    >
      <div className="dialog-header">
        <h2 id="modal-title">{dialogTitle(state, t)}</h2>
        <button
          ref={closeButton}
          type="button"
          className="ghost small"
          aria-label={t("dialog.close")}
          disabled={publishing}
          onClick={close}
        >
          <svg className="icon" viewBox="0 0 24 24" aria-hidden="true">
            <path d="M18 6 6 18M6 6l12 12" />
          </svg>
        </button>
      </div>
      <div id="modal-body">{body()}</div>
    </dialog>
  );
}

function Confirm({
  children,
  disabled,
  checked,
  onChange,
}: {
  children: ReactNode;
  disabled?: boolean;
  checked?: boolean;
  onChange?: (checked: boolean) => void;
}) {
  return (
    <label className="field-check">
      <span>{children}</span>
      <input
        type="checkbox"
        name="confirm"
        required
        disabled={disabled}
        checked={checked}
        onChange={
          checked === undefined
            ? undefined
            : (event) => onChange?.(event.currentTarget.checked)
        }
      />
    </label>
  );
}

function DialogForm({
  submit,
  danger = false,
  help,
  disabled = false,
  initialProblem,
  pending: targetPending = false,
  focusFieldAfterRejection = false,
  onSubmit,
  onCancel,
  children,
}: {
  submit: string;
  danger?: boolean;
  help: string;
  disabled?: boolean;
  initialProblem?: unknown;
  /** True while a request for this form's target is still pending. */
  pending?: boolean;
  /** Move focus to the first field after a rejected submission. */
  focusFieldAfterRejection?: boolean;
  onSubmit: (form: FormData) => Promise<void>;
  onCancel: () => void;
  children: ReactNode | ((pending: boolean) => ReactNode);
}) {
  const { t } = useI18n();
  const form = useRef<HTMLFormElement>(null);
  const submitButton = useRef<HTMLButtonElement>(null);
  const rejected = useRef(false);
  const [submitting, setSubmitting] = useState(false);
  const pending = submitting || targetPending;
  // Keep the error, not its text, so that the text follows the language menu.
  const [problem, setProblem] = useState<unknown>(initialProblem);
  useLayoutEffect(() => {
    if (!rejected.current) return;
    rejected.current = false;
    if (!focusFieldAfterRejection) return;
    const active = document.activeElement;
    if (active !== submitButton.current && active !== document.body) return;
    const target = form.current?.querySelector<HTMLElement>(
      "input:not([disabled]), textarea:not([disabled]), select:not([disabled])",
    );
    target?.focus();
  }, [problem, focusFieldAfterRejection]);
  async function handle(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault();
    if (pending || disabled) return;
    setSubmitting(true);
    setProblem(undefined);
    try {
      await onSubmit(new FormData(event.currentTarget));
    } catch (error) {
      rejected.current = true;
      setProblem(error);
    } finally {
      setSubmitting(false);
    }
  }
  return (
    <form
      ref={form}
      autoComplete="off"
      onSubmit={(event) => void handle(event)}
    >
      <p className="dialog-help">{help}</p>
      {typeof children === "function" ? children(pending) : children}
      {pending ? (
        <p className="notice notice-info" role="status">
          {t("dialog.waitingForAResponse")}
        </p>
      ) : (
        problem !== undefined && (
          <p className="notice" role="alert">
            {problemText(problem, t)}
          </p>
        )
      )}
      <div className="dialog-footer">
        <button
          type="button"
          className="secondary"
          disabled={pending}
          onClick={onCancel}
        >
          {t("common.cancel")}
        </button>
        <button
          ref={submitButton}
          className={danger ? "danger" : "primary"}
          // Keep the focused submit button in the keyboard order while the
          // request runs; native disabled moves focus to the document body.
          disabled={disabled}
          aria-disabled={pending || disabled}
        >
          {submit}
        </button>
      </div>
    </form>
  );
}

export class FormError extends Error {
  readonly key: MessageKey;
  constructor(key: MessageKey) {
    super(key);
    this.key = key;
  }
}

function problemText(problem: unknown, t: Translate): string {
  return problem instanceof FormError
    ? t(problem.key)
    : errorMessage(problem, t);
}

/** Returns the name without the edge whitespace that the API also trims. */
function trimName(text: string): string {
  return text.replace(NAME_EDGE_SPACE, "");
}

/** Returns the trimmed name. The API limits its UTF-8 bytes, not characters. */
function checkName(text: string): string {
  const name = trimName(text);
  if (new TextEncoder().encode(name).length > NAME_LIMIT) {
    throw new FormError("cloud.installationNameTooLong");
  }
  return name;
}

/** Checks the outer shape. The API validates the complete policy. */
export function checkPolicy(text: string): string {
  let value: unknown;
  try {
    value = JSON.parse(text);
  } catch {
    throw new FormError("cloud.policyNotJson");
  }
  if (typeof value !== "object" || value === null || Array.isArray(value)) {
    throw new FormError("cloud.policyNotObject");
  }
  if (!fitsPolicyLimit(text)) {
    throw new FormError("cloud.policyTooLarge");
  }
  return text;
}

function fitsPolicyLimit(text: string): boolean {
  return new TextEncoder().encode(text).length <= POLICY_LIMIT;
}

function PublishPolicy({
  installation,
  onCancel,
  onEditorReady,
  onPublish,
}: {
  installation: Installation;
  onCancel: () => void;
  onEditorReady: (editor: HTMLElement | null) => void;
  onPublish: (configuration: string, version: bigint) => Promise<void>;
}) {
  const { t } = useI18n();
  const editor = useRef<HTMLTextAreaElement>(null);
  // Confirmation applies to the exact policy text the user reviewed.
  const [confirmed, setConfirmed] = useState(false);
  // Revocation is permanent, even if a later list omits this installation.
  const [revoked, setRevoked] = useState(installation.revoked);
  if (installation.revoked && !revoked) setRevoked(true);
  // Read on every opening, then keep that revision as the base of this draft.
  const { data, error, fetchStatus, isFetchedAfterMount } = useQuery(
    CloudService.method.getInstallation,
    { installationId: installation.installationId },
    { staleTime: Infinity, refetchOnMount: "always" },
  );
  const loading = fetchStatus !== "idle" || !isFetchedAfterMount;
  const ready =
    !loading &&
    !error &&
    Boolean(data?.installation) &&
    !data?.installation?.revoked;
  useLayoutEffect(() => {
    if (ready) onEditorReady(editor.current);
  }, [ready, onEditorReady]);
  if (loading)
    return (
      <p className="caption" role="status">
        {t("cloud.loadingPolicy")}
      </p>
    );
  if (error)
    return (
      <p className="notice" role="alert">
        {errorMessage(error, t)}
      </p>
    );
  if (!data?.installation)
    return (
      <p className="caption" role="status">
        {t("cloud.loadingPolicy")}
      </p>
    );
  const {
    installation: { version },
    configurationJson,
  } = data;
  if (data.installation.revoked)
    return (
      <p className="notice" role="alert">
        {t("cloud.installationRevoked")}
      </p>
    );
  const formatted = formatPolicy(configurationJson);
  return (
    <DialogForm
      submit={t("cloud.publishPolicy")}
      help={t("cloud.publishHelp")}
      disabled={revoked}
      onCancel={onCancel}
      onSubmit={(form) =>
        onPublish(checkPolicy(String(form.get("policy"))), version)
      }
    >
      {(pending) => (
        <>
          {revoked && (
            <p className="notice" role="alert">
              {installation.name} · {t("common.revoked")}
            </p>
          )}
          <label>
            <span>
              {version === 0n
                ? t("cloud.policyFirstVersion")
                : t("cloud.policyReplaces", { version: String(version) })}
            </span>
            <textarea
              ref={editor}
              name="policy"
              className="code-input"
              required
              readOnly={revoked}
              disabled={pending}
              rows={14}
              spellCheck={false}
              defaultValue={
                fitsPolicyLimit(formatted) ? formatted : configurationJson
              }
              placeholder={`{\n  "<${t("cloud.localWorkspaceId")}>": { … }\n}`}
              onChange={() => setConfirmed(false)}
            />
          </label>
          <Confirm
            disabled={pending || revoked}
            checked={confirmed}
            onChange={setConfirmed}
          >
            {t("cloud.publishConfirm")}
          </Confirm>
        </>
      )}
    </DialogForm>
  );
}

function formatPolicy(json: string): string {
  if (json === "") return "";
  try {
    // Reformatting must not change a number that JavaScript cannot represent.
    const value: unknown = JSON.parse(json);
    return JSON.stringify(value) === json
      ? JSON.stringify(value, null, 2)
      : json;
  } catch {
    return json;
  }
}

function Details({ installation }: { installation: Installation }) {
  const { lang, t } = useI18n();
  const formatUsageHour = useMemo(
    () =>
      new Intl.DateTimeFormat(lang, {
        year: "numeric",
        month: "short",
        day: "numeric",
        hour: "2-digit",
        minute: "2-digit",
        hourCycle: "h23",
        timeZone: "UTC",
        timeZoneName: "short",
      }).format,
    [lang],
  );
  const {
    data,
    error,
    hasNextPage,
    isPending,
    isRefetching,
    isFetchingNextPage,
    isFetchNextPageError,
    fetchNextPage,
  } = useInfiniteQuery(
    CloudService.method.getInstallation,
    { installationId: installation.installationId, beforeUnix: 0n },
    {
      pageParamKey: "beforeUnix",
      getNextPageParam: ({ usage }) =>
        usage.length === USAGE_PAGE ? usage.at(-1)!.hourUnix : undefined,
    },
  );
  const [known, setKnown] = useState({
    report: installation,
    revoked: installation.revoked,
  });
  let report = installation;
  let revoked = known.revoked || installation.revoked;
  let published = data?.pages[0];
  // Every response includes the installation as of the read, even when the
  // requested usage hours are old. Revocation is independent of report time.
  for (const page of data?.pages ?? []) {
    const detail = page.installation;
    if (!detail) continue;
    if (detail.reportedUnix >= report.reportedUnix) report = detail;
    // Publishing increments the policy version independently of status reports.
    if (
      !published?.installation ||
      detail.version > published.installation.version
    )
      published = page;
    revoked ||= detail.revoked;
  }
  // A refresh can replace a page that held a newer report.
  if (known.report.reportedUnix > report.reportedUnix) report = known.report;
  if (report !== known.report || revoked !== known.revoked)
    setKnown({ report, revoked });
  useLeaseExpiry([report]);
  const { status, reportedUnix } = report;
  const usage = data?.pages.flatMap((page) => page.usage) ?? [];
  const facts: [string, string][] = [
    [t("cloud.installationId"), installation.installationId],
    [t("common.status"), installationState({ ...report, revoked }, t).label],
    [t("cloud.lastReport"), formatDateTime(fromUnix(reportedUnix))],
    [
      t("cloud.activePolicy"),
      status?.version ? `v${status.version}` : t("cloud.noneReported"),
    ],
    [
      t("cloud.leaseExpires"),
      formatInstallationDate(status?.expiresUnix ?? 0n, t),
    ],
    [
      t("cloud.lastSync"),
      formatInstallationDate(status?.lastSyncUnix ?? 0n, t),
    ],
    [
      t("cloud.heldEvents"),
      status ? formatNumber(status.held) : t("cloud.noneReported"),
    ],
  ];
  return (
    <div className="section-stack">
      {error && !isFetchNextPageError && (
        <p className="notice" role="alert">
          {errorMessage(error, t)}
        </p>
      )}
      {(isPending || isRefetching) && (
        <p className="caption" role="status">
          {t("cloud.loadingDetails")}
        </p>
      )}
      <dl className="kv-grid">
        {facts.map(([label, value]) => (
          <div className="kv-item" key={label}>
            <dt>{label}</dt>
            <dd>{value}</dd>
          </div>
        ))}
      </dl>
      {published && (
        <>
          <h3>{t("cloud.hourlyUsage")}</h3>
          {usage.length === 0 ? (
            <p className="caption">{t("cloud.noUsage")}</p>
          ) : (
            <div
              className="scroll"
              tabIndex={0}
              role="region"
              aria-label={t("cloud.hourlyUsageTable")}
            >
              <table>
                <thead>
                  <tr>
                    <th>{t("cloud.hour")}</th>
                    <th>{t("common.requests")}</th>
                    <th>{t("field.inputTokens")}</th>
                    <th>{t("field.outputTokens")}</th>
                    <th>{t("cloud.providerCost")}</th>
                  </tr>
                </thead>
                <tbody>
                  {usage.map((hour) => (
                    <tr key={String(hour.hourUnix)}>
                      <td className="installation-usage-hour">
                        {formatUsageHour(Number(hour.hourUnix) * 1000)}
                      </td>
                      <td>{formatNumber(hour.requests)}</td>
                      <td>{formatNumber(hour.inputTokens)}</td>
                      <td>{formatNumber(hour.outputTokens)}</td>
                      <td>{formatMicroUSD(hour.microUsd)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
          {hasNextPage && (
            <div className="installation-usage-pagination">
              {isFetchNextPageError && !isFetchingNextPage && (
                <p className="notice" role="alert">
                  {errorMessage(error, t)}
                </p>
              )}
              <button
                type="button"
                disabled={isFetchingNextPage}
                onClick={() => void fetchNextPage()}
              >
                {isFetchingNextPage
                  ? t("usage.loading")
                  : t("cloud.loadOlderUsage")}
              </button>
            </div>
          )}
          {published.configurationJson !== "" && (
            <details className="raw-details">
              <summary>
                {t("cloud.publishedPolicy", {
                  version: String(published.installation?.version),
                })}
              </summary>
              <pre className="code-block">
                {formatPolicy(published.configurationJson)}
              </pre>
            </details>
          )}
        </>
      )}
    </div>
  );
}

function Credentials({
  credentials,
  apiOrigin,
  onDone,
}: {
  credentials: InstallationCredentials;
  apiOrigin: string;
  onDone: () => void;
}) {
  const { t } = useI18n();
  const settings = JSON.stringify(
    {
      Endpoint: apiOrigin,
      InstallationID: credentials.installationId,
      Validity: 300000000000,
      MaxAttempts: 8,
    },
    null,
    2,
  );
  return (
    <div className="section-stack">
      <p className="notice notice-warning">{t("cloud.credentialsNotice")}</p>
      <Secret name="HYBRID_TOKEN" value={credentials.token} />
      <Secret
        name="HYBRID_SIGNING_KEY"
        value={btoa(String.fromCharCode(...credentials.signingKey))}
      />
      <Secret name="HYBRID" value={settings} />
      <div className="dialog-footer">
        <button type="button" className="primary" onClick={onDone}>
          {t("cloud.credentialsStored")}
        </button>
      </div>
    </div>
  );
}

function Secret({ name, value }: { name: string; value: string }) {
  const { t } = useI18n();
  const { state, copy } = useCopyState();
  return (
    <div className="section-stack">
      <h3>{name}</h3>
      <div className="installation-secret">
        <pre className="code-block">{value}</pre>
        <button
          type="button"
          className="small"
          aria-label={t("cloud.actionFor", {
            action: t("common.copy"),
            name,
          })}
          onClick={() => void copy(value)}
        >
          {state === CopyState.Copied ? t("common.copied") : t("common.copy")}
        </button>
      </div>
      {state === CopyState.Failed && (
        <p className="notice" role="alert">
          {t("cloud.copyFailed")}
        </p>
      )}
    </div>
  );
}
