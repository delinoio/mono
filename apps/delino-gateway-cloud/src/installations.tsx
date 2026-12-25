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
} from "@apps/delino-gateway/embed";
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
} from "@delino/gateway-protos/v1/cloud_pb";
import {
  type ReactNode,
  type SubmitEvent,
  useEffect,
  useEffectEvent,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { errorMessage } from "./api.ts";
import "./installations.css";

/** One page of `GetInstallation` holds at most this many usage hours. */
const USAGE_PAGE = 168;

/** The largest policy that the API accepts, in bytes. */
const POLICY_LIMIT = 2 << 20;

enum DialogKind {
  Register = "register",
  Details = "details",
  Publish = "publish",
  Rotate = "rotate",
  Revoke = "revoke",
  Credentials = "credentials",
}

type DialogState =
  | { kind: DialogKind.Register }
  | {
      kind:
        | DialogKind.Details
        | DialogKind.Publish
        | DialogKind.Rotate
        | DialogKind.Revoke;
      installation: Installation;
    }
  | { kind: DialogKind.Credentials; credentials: InstallationCredentials };

function fromUnix(seconds: bigint): string | undefined {
  return seconds === 0n
    ? undefined
    : new Date(Number(seconds) * 1000).toISOString();
}

/** The state that the last report supports. A report can be out of date. */
export function installationState(
  { revoked, status, reportedUnix }: Installation,
  now = Date.now(),
): { label: string; tone: BadgeTone } {
  if (revoked) return { label: "Revoked", tone: BadgeTone.Danger };
  if (!status || reportedUnix === 0n)
    return { label: "Not connected", tone: BadgeTone.Neutral };
  if (Number(status.expiresUnix) * 1000 <= now)
    return { label: "Lease expired", tone: BadgeTone.Warning };
  if (!status.serving) return { label: "Not serving", tone: BadgeTone.Warning };
  if (status.syncFailed)
    return { label: "Serving · sync failed", tone: BadgeTone.Warning };
  return { label: "Serving", tone: BadgeTone.Success };
}

/** Renders the caller again when the lease of a shown installation expires. */
function useLeaseExpiry(installations: readonly Installation[]) {
  const [now, setNow] = useState(Date.now);
  const next = Math.min(
    ...installations
      .map(({ status }) => Number(status?.expiresUnix ?? 0n) * 1000)
      .filter((expiry) => expiry > now),
  );
  useEffect(() => {
    if (next === Infinity) return;
    // Longer delays overflow the browser timer. A lease lasts five minutes.
    const delay = Math.min(Math.max(next - Date.now(), 0), 2 ** 31 - 1);
    const timer = window.setTimeout(() => setNow(Date.now()), delay);
    return () => window.clearTimeout(timer);
  }, [next, now]);
}

export function InstallationsPage({
  apiOrigin,
  refreshed,
}: {
  apiOrigin: string;
  /** Changes each time the user refreshes the console. */
  refreshed: unknown;
}) {
  const { data, error, isPending, refetch } = useQuery(
    CloudService.method.listInstallations,
  );
  const [dialog, setDialog] = useState<DialogState>();
  const [shown, setShown] = useState(refreshed);
  const reload = useEffectEvent(() => {
    if (shown === refreshed) return;
    setShown(refreshed);
    void refetch();
  });
  useEffect(() => reload(), [refreshed]);

  const installations = data?.installations ?? [];
  useLeaseExpiry(installations);
  return (
    <>
      <div className="page-header">
        <div className="page-title-group">
          <h1 id="title" tabIndex={-1}>
            Installations
          </h1>
          <p id="description">
            Manage policy for self-hosted Gateways that connect through Hybrid.
          </p>
        </div>
        <div className="page-primary-action">
          <button
            type="button"
            className="primary"
            onClick={() => setDialog({ kind: DialogKind.Register })}
          >
            Register installation
          </button>
        </div>
      </div>
      {error && (
        <p className="notice" role="alert">
          {errorMessage(error)}
        </p>
      )}
      {isPending ? (
        <p className="caption" role="status">
          Loading installations…
        </p>
      ) : installations.length === 0 && !error ? (
        <EmptyState
          title="No installations yet"
          description="Register a self-hosted Gateway to manage its policy here. Its provider keys and inference data stay local."
        />
      ) : (
        installations.length > 0 && (
          <article className="table-card">
            <div
              className="scroll"
              tabIndex={0}
              role="region"
              aria-label="Installations table"
            >
              <table>
                <thead>
                  <tr>
                    <th>Name</th>
                    <th>Status</th>
                    <th>Policy</th>
                    <th>Last report</th>
                    <th className="cell-actions">Actions</th>
                  </tr>
                </thead>
                <tbody>
                  {installations.map((installation) => (
                    <InstallationRow
                      key={installation.installationId}
                      installation={installation}
                      onOpen={setDialog}
                    />
                  ))}
                </tbody>
              </table>
            </div>
          </article>
        )
      )}
      {dialog && (
        <InstallationDialog
          // Remount for each step so that no input or secret carries over.
          key={dialog.kind}
          state={dialog}
          apiOrigin={apiOrigin}
          onOpen={setDialog}
          onClose={() => setDialog(undefined)}
          onChanged={() => void refetch()}
        />
      )}
    </>
  );
}

function InstallationRow({
  installation,
  onOpen,
}: {
  installation: Installation;
  onOpen: (dialog: DialogState) => void;
}) {
  const state = installationState(installation);
  const { name, version, revoked, reportedUnix } = installation;
  const action = (
    kind:
      | DialogKind.Details
      | DialogKind.Publish
      | DialogKind.Rotate
      | DialogKind.Revoke,
    label: string,
    className: string,
  ) => (
    <button
      type="button"
      className={className}
      aria-label={`${label} ${name}`}
      onClick={() => onOpen({ kind, installation })}
    >
      {label}
    </button>
  );
  return (
    <tr>
      <td>
        <div className="installation-name cell-strong">{name}</div>
      </td>
      <td>
        <Badge tone={state.tone} dot>
          {state.label}
        </Badge>
      </td>
      <td>{version === 0n ? "Not published" : `v${version}`}</td>
      <td>{formatRelativeTime(fromUnix(reportedUnix))}</td>
      <td className="cell-actions">
        <div className="row row-end">
          {action(DialogKind.Details, "Details", "link")}
          {!revoked && (
            <>
              {action(DialogKind.Publish, "Publish policy", "link")}
              {action(DialogKind.Rotate, "Rotate", "link")}
              {action(DialogKind.Revoke, "Revoke", "danger-subtle small")}
            </>
          )}
        </div>
      </td>
    </tr>
  );
}

function dialogTitle(state: DialogState): string {
  switch (state.kind) {
    case DialogKind.Register:
      return "Register installation";
    case DialogKind.Credentials:
      return "Copy your credentials now";
    case DialogKind.Details:
      return state.installation.name;
    case DialogKind.Publish:
      return `Publish policy to ${state.installation.name}`;
    case DialogKind.Rotate:
      return `Rotate credentials of ${state.installation.name}`;
    case DialogKind.Revoke:
      return `Revoke ${state.installation.name}`;
  }
}

function InstallationDialog({
  state,
  apiOrigin,
  onOpen,
  onClose,
  onChanged,
}: {
  state: DialogState;
  apiOrigin: string;
  onOpen: (dialog: DialogState) => void;
  onClose: () => void;
  onChanged: () => void;
}) {
  const client = createClient(CloudService, useTransport());
  const dialog = useRef<HTMLDialogElement>(null);
  useLayoutEffect(() => {
    const node = dialog.current!;
    node.showModal();
    node
      .querySelector<HTMLElement>("#modal-body :is(input, textarea, button)")
      ?.focus();
    return () => node.close();
  }, []);
  const close = () => dialog.current?.close();

  function body() {
    switch (state.kind) {
      case DialogKind.Register:
        return (
          <DialogForm
            submit="Register"
            help="Credentials for this installation appear once after you register it."
            onCancel={close}
            // The API returns the credentials once, so show them also when the
            // user closed this dialog before the reply.
            onSubmit={async (form) => {
              const { credentials } = await client.registerInstallation({
                name: String(form.get("name")).trim(),
              });
              onChanged();
              onOpen({
                kind: DialogKind.Credentials,
                credentials: credentials!,
              });
            }}
          >
            <label>
              <span>Name</span>
              <input
                name="name"
                required
                pattern=".*\S.*"
                maxLength={128}
                spellCheck={false}
                placeholder="edge-seoul"
              />
            </label>
          </DialogForm>
        );
      case DialogKind.Rotate:
        return (
          <DialogForm
            submit="Rotate credentials"
            danger
            help="Both current credentials stop working immediately. Update every replica of the installation. It keeps serving until its last lease expires, which takes up to five minutes."
            onCancel={close}
            onSubmit={async () => {
              const { credentials } = await client.rotateInstallation({
                installationId: state.installation.installationId,
              });
              onChanged();
              onOpen({
                kind: DialogKind.Credentials,
                credentials: credentials!,
              });
            }}
          >
            <Confirm>Replace both credentials</Confirm>
          </DialogForm>
        );
      case DialogKind.Revoke:
        return (
          <DialogForm
            submit="Revoke installation"
            danger
            help="You cannot undo this. Policy renewals and usage reports stop. The last policy can stay active for up to five minutes."
            onCancel={close}
            onSubmit={async () => {
              await client.revokeInstallation({
                installationId: state.installation.installationId,
              });
              onChanged();
              close();
            }}
          >
            <Confirm>Permanently revoke this installation</Confirm>
          </DialogForm>
        );
      case DialogKind.Publish:
        return (
          <PublishPolicy
            installation={state.installation}
            onCancel={close}
            onPublish={async (configurationJson, expectedVersion) => {
              await client.publishPolicy({
                installationId: state.installation.installationId,
                configurationJson,
                expectedVersion,
              });
              onChanged();
              close();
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
      onClose={onClose}
    >
      <div className="dialog-header">
        <h2 id="modal-title">{dialogTitle(state)}</h2>
        <button
          type="button"
          className="ghost small"
          aria-label="Close"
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

function Confirm({ children }: { children: ReactNode }) {
  return (
    <label className="field-check">
      <span>{children}</span>
      <input type="checkbox" name="confirm" required />
    </label>
  );
}

function DialogForm({
  submit,
  danger = false,
  help,
  disabled = false,
  onSubmit,
  onCancel,
  children,
}: {
  submit: string;
  danger?: boolean;
  help: string;
  disabled?: boolean;
  onSubmit: (form: FormData) => Promise<void>;
  onCancel: () => void;
  children: ReactNode;
}) {
  const [pending, setPending] = useState(false);
  const [problem, setProblem] = useState("");
  async function handle(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault();
    if (pending) return;
    setPending(true);
    setProblem("");
    try {
      await onSubmit(new FormData(event.currentTarget));
    } catch (error) {
      setProblem(
        error instanceof PolicyError ? error.message : errorMessage(error),
      );
    } finally {
      setPending(false);
    }
  }
  return (
    <form autoComplete="off" onSubmit={(event) => void handle(event)}>
      <p className="dialog-help">{help}</p>
      {children}
      {pending ? (
        <p className="notice notice-info" role="status">
          Waiting for a response…
        </p>
      ) : (
        problem && (
          <p className="notice" role="alert">
            {problem}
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
          Cancel
        </button>
        <button
          className={danger ? "danger" : "primary"}
          disabled={pending || disabled}
        >
          {submit}
        </button>
      </div>
    </form>
  );
}

class PolicyError extends Error {}

/** Checks the outer shape. The API validates the complete policy. */
export function checkPolicy(text: string): string {
  let value: unknown;
  try {
    value = JSON.parse(text);
  } catch {
    throw new PolicyError("Enter the policy as valid JSON.");
  }
  if (typeof value !== "object" || value === null || Array.isArray(value)) {
    throw new PolicyError(
      "Enter one JSON object that maps each local workspace ID to its settings.",
    );
  }
  if (new TextEncoder().encode(text).length > POLICY_LIMIT) {
    throw new PolicyError("The policy exceeds 2 MiB.");
  }
  return text;
}

function PublishPolicy({
  installation,
  onCancel,
  onPublish,
}: {
  installation: Installation;
  onCancel: () => void;
  onPublish: (configuration: string, version: bigint) => Promise<void>;
}) {
  // Edit the version that this request returns, not the older list row. The
  // API rejects the publication if another one happens in the meantime.
  const { data, error } = useQuery(
    CloudService.method.getInstallation,
    { installationId: installation.installationId },
    { staleTime: Infinity },
  );
  if (error)
    return (
      <p className="notice" role="alert">
        {errorMessage(error)}
      </p>
    );
  if (!data?.installation)
    return (
      <p className="caption" role="status">
        Loading the current policy…
      </p>
    );
  const { version } = data.installation;
  return (
    <DialogForm
      submit="Publish policy"
      help="Enter the complete policy of every local workspace. Leave out provider secrets and customer data. The installation checks the policy against its own provider registry."
      onCancel={onCancel}
      onSubmit={(form) =>
        onPublish(checkPolicy(String(form.get("policy"))), version)
      }
    >
      <label>
        <span>
          Policy (JSON) ·{" "}
          {version === 0n ? "first version" : `replaces v${version}`}
        </span>
        <textarea
          name="policy"
          className="code-input"
          required
          rows={14}
          spellCheck={false}
          defaultValue={formatPolicy(data.configurationJson)}
          placeholder={'{\n  "<local workspace ID>": { … }\n}'}
        />
      </label>
      <Confirm>Replace the policy of this installation</Confirm>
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
  const { data, error, hasNextPage, isFetchingNextPage, fetchNextPage } =
    useInfiniteQuery(
      CloudService.method.getInstallation,
      { installationId: installation.installationId, beforeUnix: 0n },
      {
        pageParamKey: "beforeUnix",
        getNextPageParam: ({ usage }) =>
          usage.length === USAGE_PAGE ? usage.at(-1)!.hourUnix : undefined,
      },
    );
  const latest = data?.pages[0];
  useLeaseExpiry(latest?.installation ? [latest.installation] : []);
  const status = latest?.installation?.status;
  const usage = data?.pages.flatMap((page) => page.usage) ?? [];
  const facts: [string, string][] = latest?.installation
    ? [
        ["Installation ID", installation.installationId],
        ["Status", installationState(latest.installation).label],
        [
          "Last report",
          formatDateTime(fromUnix(latest.installation.reportedUnix)),
        ],
        [
          "Active policy",
          status?.version ? `v${status.version}` : "None reported",
        ],
        ["Lease expires", formatDateTime(fromUnix(status?.expiresUnix ?? 0n))],
        ["Last sync", formatDateTime(fromUnix(status?.lastSyncUnix ?? 0n))],
        ["Held events", formatNumber(Number(status?.held ?? 0n))],
      ]
    : [];
  return (
    <div className="section-stack">
      {error && (
        <p className="notice" role="alert">
          {errorMessage(error)}
        </p>
      )}
      {!latest && !error && (
        <p className="caption" role="status">
          Loading details…
        </p>
      )}
      {latest && (
        <>
          <dl className="kv-grid">
            {facts.map(([label, value]) => (
              <div className="kv-item" key={label}>
                <dt>{label}</dt>
                <dd>{value}</dd>
              </div>
            ))}
          </dl>
          <h3>Hourly usage</h3>
          {usage.length === 0 ? (
            <p className="caption">No usage reported yet.</p>
          ) : (
            <div
              className="scroll"
              tabIndex={0}
              role="region"
              aria-label="Hourly usage table"
            >
              <table>
                <thead>
                  <tr>
                    <th>Hour</th>
                    <th>Requests</th>
                    <th>Input tokens</th>
                    <th>Output tokens</th>
                    <th>Provider cost</th>
                  </tr>
                </thead>
                <tbody>
                  {usage.map((hour) => (
                    <tr key={String(hour.hourUnix)}>
                      <td>{formatDateTime(fromUnix(hour.hourUnix))}</td>
                      <td>{formatNumber(Number(hour.requests))}</td>
                      <td>{formatNumber(Number(hour.inputTokens))}</td>
                      <td>{formatNumber(Number(hour.outputTokens))}</td>
                      <td>{formatMicroUSD(Number(hour.microUsd))}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
          {hasNextPage && (
            <button
              type="button"
              disabled={isFetchingNextPage}
              onClick={() => void fetchNextPage()}
            >
              {isFetchingNextPage ? "Loading…" : "Load older usage"}
            </button>
          )}
          {latest.configurationJson !== "" && (
            <details className="raw-details">
              <summary>
                Published policy (v{String(latest.installation?.version)})
              </summary>
              <pre className="code-block">
                {formatPolicy(latest.configurationJson)}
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
      <p className="notice notice-warning">
        This dialog shows the token and the signing key only once. Store both in
        the secret manager of the installation, then restart it.
      </p>
      <Secret name="HYBRID_TOKEN" value={credentials.token} />
      <Secret
        name="HYBRID_SIGNING_KEY"
        value={btoa(String.fromCharCode(...credentials.signingKey))}
      />
      <Secret name="HYBRID" value={settings} />
      <div className="dialog-footer">
        <button type="button" className="primary" onClick={onDone}>
          I stored both credentials
        </button>
      </div>
    </div>
  );
}

function Secret({ name, value }: { name: string; value: string }) {
  const { state, copy } = useCopyState();
  return (
    <div className="section-stack">
      <h3>{name}</h3>
      <div className="installation-secret">
        <pre className="code-block">{value}</pre>
        <button
          type="button"
          className="small"
          aria-label={`Copy ${name}`}
          onClick={() => void copy(value)}
        >
          {state === CopyState.Copied ? "Copied" : "Copy"}
        </button>
      </div>
      {state === CopyState.Failed && (
        <p className="notice" role="alert">
          Could not copy automatically. Select and copy the value manually.
        </p>
      )}
    </div>
  );
}
