// SPDX-License-Identifier: Apache-2.0
import { useLayoutEffect, useRef, useState, type SubmitEvent } from "react";
import { ConnectAccountForm, OwnAccountCheck, PoolForm } from "./account-forms";
import {
  asArray,
  asRecord,
  BadgeTone,
  formatCell,
  redactValue,
} from "./format";
import {
  canOperate,
  changedModel,
  confirmationAction,
  execute,
  friendly,
  inputFor,
  getHost,
  ManagementError,
  operationFor,
  operations,
  presetProvider,
  type Action,
  type Field,
  type Page,
  type Result,
  type Session,
  type Values,
} from "./operations";
import { ResultContent } from "./result";
import { Badge, RawJsonDetails } from "./ui";

type Method = Action | "config.apply";
interface Confirmation {
  method: "config.apply" | "config.rollback" | "backup.restore";
  params: Values;
}
export type DialogView =
  | { row: Values; page: Page }
  | { action: Action; initial?: Record<string, string> }
  | {
      method: Method;
      result: Result;
      confirmation?: Confirmation;
      // The result of a confirmed request. Restore and rollback reuse their
      // preview method, so the method alone cannot tell the phases apart.
      applied?: boolean;
    };

const keyActions: Action[] = [
  "policy.get",
  "key.derive",
  "key.update",
  "key.rotate",
  "key.schedule",
  "key.cancel",
  "key.revoke",
];

const confirmLabels = {
  "config.apply": "Apply revision",
  "config.rollback": "Roll back configuration",
  "backup.restore": "Restore backup",
};

const destructiveMethods = new Set<Method>([
  "provider.delete",
  "credential.revoke",
  "alias.delete",
  "pool.delete",
  "cache.invalidate",
  "key.cancel",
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

function Input({
  field: [key, title, kind = "text", preset],
  initial,
}: {
  field: Field;
  initial?: string;
}) {
  const optional = key.endsWith("?");
  const props = {
    name: key,
    required: !optional,
    spellCheck: false,
    defaultValue: initial ?? preset,
  };
  if (kind === "check") {
    return (
      <label className="field-check">
        <span>
          {title}
          {optional && " (optional)"}
        </span>
        <input
          name={key}
          required={!optional}
          type="checkbox"
          defaultChecked={props.defaultValue === "on"}
        />
      </label>
    );
  }
  return (
    <label>
      <span>
        {title}
        {optional && " (optional)"}
      </span>
      {Array.isArray(kind) ? (
        <select {...props}>
          {kind.map((value) => (
            <option key={value}>{value}</option>
          ))}
        </select>
      ) : kind === "area" || kind === "json" ? (
        <textarea
          {...props}
          className={kind === "json" ? "code-input" : undefined}
        />
      ) : (
        <input
          {...props}
          type={
            kind === "date" ? "datetime-local" : kind === "list" ? "text" : kind
          }
          min={kind === "number" ? 0 : undefined}
        />
      )}
    </label>
  );
}

enum RouteTarget {
  Provider = "Provider",
  Pool = "Pool",
}

// Zero keeps the limit of the model, which a pool always takes from the catalog.
const defaultContext: Record<RouteTarget, string> = {
  [RouteTarget.Provider]: "8192",
  [RouteTarget.Pool]: "0",
};

interface RouteDraft {
  Target: RouteTarget;
  Provider: string;
  Pool: string;
  Key: string;
  Model: string;
  Context: string;
  Features: string;
  InputUSD: string;
  OutputUSD: string;
  Free: boolean;
  // Stored route settings that the form does not show.
  hidden: Values;
}

function emptyRoute(): RouteDraft {
  return {
    Target: RouteTarget.Provider,
    Provider: "",
    Pool: "",
    Key: "",
    Model: "",
    Context: defaultContext[RouteTarget.Provider],
    Features: "",
    InputUSD: "",
    OutputUSD: "",
    Free: false,
    hidden: {},
  };
}

function routeDraft(route: Values): RouteDraft {
  const {
    Provider,
    Pool,
    Key,
    Model,
    Context,
    Features,
    InputUSD,
    OutputUSD,
    Free,
    ...hidden
  } = route;
  return {
    Target: Pool ? RouteTarget.Pool : RouteTarget.Provider,
    Provider: String(Provider ?? ""),
    Pool: String(Pool ?? ""),
    Key: String(Key ?? ""),
    Model: String(Model ?? ""),
    Context: Context != null ? String(Context) : "8192",
    Features: Array.isArray(Features) ? Features.join(", ") : "",
    InputUSD: String(InputUSD ?? ""),
    OutputUSD: String(OutputUSD ?? ""),
    Free: Boolean(Free),
    hidden,
  };
}

// Price overrides that the form does not show. A free route rejects a nonzero one.
const hiddenRates = [
  "CachedUSD",
  "CacheWriteUSD",
  "Tiers",
  "ReasoningUSD",
  "ImageUSD",
  "AudioSecondUSD",
  "VideoSecondUSD",
];

// The pool selects the account, so its route cannot set these stored fields.
const providerFields = [
  "Version",
  "Region",
  "RetentionDays",
  "KeyPriority",
  "Weight",
];

function AliasRouteBuilder({
  initial,
  pending,
  statusFeedback,
  onCancel,
  onSubmitParams,
}: {
  initial?: Record<string, string>;
  pending: boolean;
  statusFeedback: React.ReactNode;
  onCancel: () => void;
  onSubmitParams: (params: Values) => void;
}) {
  const [name, setName] = useState(initial?.Name ?? "");
  // The alias as stored before this edit. alias.set replaces the whole alias, so
  // the submission carries every setting that the form does not show.
  const [stored] = useState(() =>
    asRecord(initial?.Alias ? JSON.parse(initial.Alias) : {}),
  );
  const [routes, setRoutes] = useState<RouteDraft[]>(() => {
    const drafts = asArray(stored.Routes).map(routeDraft);
    return drafts.length ? drafts : [emptyRoute()];
  });
  const [localError, setLocalError] = useState("");

  function updateRoute(index: number, patch: Partial<RouteDraft>) {
    setRoutes((current) =>
      current.map((item, i) => (i === index ? { ...item, ...patch } : item)),
    );
  }

  function retarget(index: number, route: RouteDraft, Target: RouteTarget) {
    const untouched = route.Context === defaultContext[route.Target];
    updateRoute(index, {
      Target,
      ...(untouched && { Context: defaultContext[Target] }),
    });
  }

  function moveRoute(index: number, delta: number) {
    setRoutes((current) => {
      const target = index + delta;
      if (target < 0 || target >= current.length) return current;
      const next = [...current];
      [next[index], next[target]] = [next[target], next[index]];
      return next;
    });
  }

  function handleSubmit(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault();
    setLocalError("");
    const trimmedName = name.trim();
    if (!trimmedName) {
      setLocalError("Check Name.");
      return;
    }
    const built: Values[] = [];
    for (let i = 0; i < routes.length; i++) {
      const r = routes[i];
      const pooled = r.Target === RouteTarget.Pool;
      const target = r[r.Target].trim();
      if (!target || !r.Model.trim()) {
        setLocalError(
          `Route ${i + 1} requires both ${r.Target} and Upstream model.`,
        );
        return;
      }
      const ctx = Number(r.Context.trim() || defaultContext[r.Target]);
      if (!Number.isSafeInteger(ctx) || ctx < 0) {
        setLocalError(`Route ${i + 1} needs a whole number for Context limit.`);
        return;
      }
      const entry: Values = {
        ...r.hidden,
        [r.Target]: target,
        Model: r.Model.trim(),
        Context: ctx,
      };
      if (pooled) for (const field of providerFields) delete entry[field];
      else if (r.Key.trim()) entry.Key = r.Key.trim();
      if (r.Features.trim()) {
        const parts = r.Features.split(",").map((s) => s.trim());
        if (parts.includes("")) {
          setLocalError(`Remove empty entries in Route ${i + 1} Features.`);
          return;
        }
        entry.Features = parts;
      }
      if (r.InputUSD.trim()) entry.InputUSD = r.InputUSD.trim();
      if (r.OutputUSD.trim()) entry.OutputUSD = r.OutputUSD.trim();
      if (r.Free) {
        entry.Free = true;
        for (const rate of hiddenRates) {
          if (Number(entry[rate] || 0) !== 0) delete entry[rate];
        }
      }
      built.push(entry);
    }
    const orphaned = asArray(stored.Rules).find(
      (rule) => !built.some((entry) => entry.Model === rule.Model),
    );
    if (orphaned) {
      setLocalError(
        `Routing rule ${String(orphaned.Name)} prefers model ${String(orphaned.Model)}. Keep a route with that model.`,
      );
      return;
    }
    onSubmitParams({ ...stored, Name: trimmedName, Routes: built });
  }

  return (
    <form autoComplete="off" onSubmit={handleSubmit}>
      <label>
        <span>Alias name</span>
        <input
          name="Name"
          required
          spellCheck={false}
          placeholder="coding-primary"
          value={name}
          onChange={(e) => setName(e.target.value)}
        />
      </label>
      <div className="route-builder-list">
        {routes.map((route, index) => (
          <fieldset className="route-builder-card" key={index}>
            <div className="route-builder-head">
              <div className="row">
                <Badge
                  tone={index === 0 ? BadgeTone.Accent : BadgeTone.Neutral}
                >
                  {index === 0 ? "1 · Primary" : `${index + 1} · Fallback`}
                </Badge>
              </div>
              <div className="row">
                {index > 0 && (
                  <button
                    type="button"
                    className="ghost small"
                    onClick={() => moveRoute(index, -1)}
                  >
                    Move up
                  </button>
                )}
                {index < routes.length - 1 && (
                  <button
                    type="button"
                    className="ghost small"
                    onClick={() => moveRoute(index, 1)}
                  >
                    Move down
                  </button>
                )}
                {routes.length > 1 && (
                  <button
                    type="button"
                    className="danger-subtle small"
                    onClick={() =>
                      setRoutes((curr) => curr.filter((_, i) => i !== index))
                    }
                  >
                    Remove
                  </button>
                )}
              </div>
            </div>
            <div className="form-grid-2">
              <label>
                <span>Route to</span>
                <select
                  value={route.Target}
                  onChange={(e) =>
                    retarget(index, route, e.target.value as RouteTarget)
                  }
                >
                  <option value={RouteTarget.Provider}>Provider</option>
                  <option value={RouteTarget.Pool}>Account pool</option>
                </select>
              </label>
              {route.Target === RouteTarget.Pool ? (
                <label>
                  <span>Pool name</span>
                  <input
                    required
                    spellCheck={false}
                    placeholder="coding-pool"
                    value={route.Pool}
                    onChange={(e) =>
                      updateRoute(index, { Pool: e.target.value })
                    }
                  />
                </label>
              ) : (
                <label>
                  <span>Provider name</span>
                  <input
                    required
                    spellCheck={false}
                    placeholder="openai"
                    value={route.Provider}
                    onChange={(e) =>
                      updateRoute(index, { Provider: e.target.value })
                    }
                  />
                </label>
              )}
              <label>
                <span>Upstream model</span>
                <input
                  required
                  spellCheck={false}
                  placeholder="gpt-5"
                  value={route.Model}
                  onChange={(e) =>
                    updateRoute(index, { Model: e.target.value })
                  }
                />
              </label>
              {route.Target === RouteTarget.Provider && (
                <label>
                  <span>Provider key name (optional)</span>
                  <input
                    spellCheck={false}
                    placeholder="prod-openai"
                    value={route.Key}
                    onChange={(e) =>
                      updateRoute(index, { Key: e.target.value })
                    }
                  />
                </label>
              )}
              <label>
                <span>
                  {route.Target === RouteTarget.Pool
                    ? "Context limit in tokens (0 for the limit of the model)"
                    : "Context limit in tokens"}
                </span>
                <input
                  type="number"
                  min={0}
                  required
                  value={route.Context}
                  onChange={(e) =>
                    updateRoute(index, { Context: e.target.value })
                  }
                />
              </label>
              <label>
                <span>Input USD per token (optional)</span>
                <input
                  spellCheck={false}
                  placeholder="0.0000025"
                  value={route.InputUSD}
                  onChange={(e) =>
                    updateRoute(index, { InputUSD: e.target.value })
                  }
                />
              </label>
              <label>
                <span>Output USD per token (optional)</span>
                <input
                  spellCheck={false}
                  placeholder="0.00001"
                  value={route.OutputUSD}
                  onChange={(e) =>
                    updateRoute(index, { OutputUSD: e.target.value })
                  }
                />
              </label>
            </div>
            <div className="form-grid-2">
              <label>
                <span>Features, comma-separated (optional)</span>
                <input
                  spellCheck={false}
                  placeholder="tools, vision"
                  value={route.Features}
                  onChange={(e) =>
                    updateRoute(index, { Features: e.target.value })
                  }
                />
              </label>
              <label className="field-check">
                <span>This model is free (optional)</span>
                <input
                  type="checkbox"
                  checked={route.Free}
                  onChange={(e) =>
                    updateRoute(index, { Free: e.target.checked })
                  }
                />
              </label>
            </div>
          </fieldset>
        ))}
      </div>
      <div>
        <button
          type="button"
          className="secondary small"
          onClick={() => setRoutes((curr) => [...curr, emptyRoute()])}
        >
          + Add fallback route
        </button>
      </div>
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
          Cancel
        </button>
        <button className="primary" disabled={pending}>
          Bind alias
        </button>
      </div>
    </form>
  );
}

/** `initial.OwnAccount` asks for the confirmation of a person's own account. */
function CredentialForm({
  initial,
  pending,
  statusFeedback,
  onCancel,
  onSubmitParams,
}: {
  initial?: Record<string, string>;
  pending: boolean;
  statusFeedback: React.ReactNode;
  onCancel: () => void;
  onSubmitParams: (params: Values) => void;
}) {
  const [sourceMode, setSourceMode] = useState<"secret" | "ref">("secret");
  const [localError, setLocalError] = useState("");

  function handleSubmit(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault();
    setLocalError("");
    try {
      const formData = new FormData(event.currentTarget);
      if (sourceMode === "secret") formData.delete("Ref?");
      else formData.delete("Secret?");
      const params = inputFor(operationFor("credential.set"), formData);
      if (initial?.OwnAccount) params.OwnAccount = true;
      onSubmitParams(params);
    } catch (error) {
      setLocalError(
        error instanceof Error ? error.message : "Check your input.",
      );
    }
  }

  return (
    <form autoComplete="off" onSubmit={handleSubmit}>
      <p className="dialog-help">{operationFor("credential.set").help}</p>
      <div className="form-grid-2">
        <Input
          field={["Provider", "Provider name"]}
          initial={initial?.Provider}
        />
        <Input field={["Name", "Name"]} initial={initial?.Name} />
      </div>
      {!getHost() && (
        <div
          className="segmented-inline"
          role="group"
          aria-label="Credential source"
        >
          <button
            type="button"
            className={
              sourceMode === "secret" ? "seg-btn seg-btn-active" : "seg-btn"
            }
            aria-pressed={sourceMode === "secret"}
            onClick={() => setSourceMode("secret")}
          >
            Direct secret
          </button>
          <button
            type="button"
            className={
              sourceMode === "ref" ? "seg-btn seg-btn-active" : "seg-btn"
            }
            aria-pressed={sourceMode === "ref"}
            onClick={() => setSourceMode("ref")}
          >
            Secret reference
          </button>
        </div>
      )}
      {sourceMode === "secret" ? (
        <label>
          <span>New secret</span>
          <input
            name="Secret?"
            type="password"
            required
            autoComplete="off"
            placeholder="sk-…"
          />
        </label>
      ) : (
        <label>
          <span>Secret reference</span>
          <input
            name="Ref?"
            type="text"
            required
            spellCheck={false}
            placeholder="team-inference"
          />
        </label>
      )}
      <details className="raw-details">
        <summary>
          Optional account, quota group &amp; scope restrictions
        </summary>
        <div className="section-stack">
          <div className="form-grid-2">
            <Input
              field={["Account?", "Upstream account"]}
              initial={initial?.["Account?"]}
            />
            <Input
              field={["QuotaGroup?", "Shared quota group"]}
              initial={initial?.["QuotaGroup?"]}
            />
          </div>
          <Input
            field={["Users?", "Allowed user IDs, comma-separated", "list"]}
            initial={initial?.["Users?"]}
          />
          <Input
            field={[
              "Keys?",
              "Allowed virtual key IDs, comma-separated",
              "list",
            ]}
            initial={initial?.["Keys?"]}
          />
          <Input
            field={["Models?", "Allowed models, comma-separated", "list"]}
            initial={initial?.["Models?"]}
          />
        </div>
      </details>
      {initial?.OwnAccount && <OwnAccountCheck />}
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
          Cancel
        </button>
        <button className="primary" disabled={pending}>
          Save provider key
        </button>
      </div>
    </form>
  );
}

function PolicyForm({
  initial,
  pending,
  statusFeedback,
  onCancel,
  onSubmitParams,
}: {
  initial?: Record<string, string>;
  pending: boolean;
  statusFeedback: React.ReactNode;
  onCancel: () => void;
  onSubmitParams: (params: Values) => void;
}) {
  const [advanced, setAdvanced] = useState(false);
  const [keyId, setKeyId] = useState(initial?.["Key?"] ?? "");
  const [budget, setBudget] = useState(initial?.Budget ?? "1000000");
  const [rpm, setRpm] = useState(initial?.RPM ?? "60");
  const [concurrency, setConcurrency] = useState(initial?.Concurrency ?? "5");
  const [requestsCap, setRequestsCap] = useState(initial?.Requests ?? "");
  const [tokensCap, setTokensCap] = useState(initial?.Tokens ?? "");
  const [models, setModels] = useState(initial?.Models ?? "");
  const [providers, setProviders] = useState(initial?.Providers ?? "");
  const [limitsJson, setLimitsJson] = useState(
    initial?.Limits ?? '{"Budget":1000000,"RPM":60,"Concurrency":5}',
  );
  const [accessJson, setAccessJson] = useState(initial?.Access ?? "{}");
  const [guardJson, setGuardJson] = useState(initial?.Guard ?? "{}");
  const [confirmed, setConfirmed] = useState(false);
  const [localError, setLocalError] = useState("");

  function handleSubmit(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault();
    setLocalError("");
    if (!confirmed) {
      setLocalError("Check Replace the selected policy.");
      return;
    }
    try {
      let Limits: Values;
      let Access: Values;
      const Guard = JSON.parse(guardJson || "{}") as Values;
      if (advanced) {
        Limits = JSON.parse(limitsJson || "{}") as Values;
        Access = JSON.parse(accessJson || "{}") as Values;
      } else {
        Limits = {};
        for (const [k, raw] of [
          ["Budget", budget],
          ["RPM", rpm],
          ["Concurrency", concurrency],
          ["Requests", requestsCap],
          ["Tokens", tokensCap],
        ] as const) {
          if (raw.trim() !== "") {
            const n = Number(raw.trim());
            if (!Number.isSafeInteger(n) || n < 0)
              throw Error(`Enter a whole number for ${k}.`);
            Limits[k] = n;
          }
        }
        Access = {};
        if (models.trim()) {
          Access.Models = models
            .split(",")
            .map((s) => s.trim())
            .filter(Boolean);
        }
        if (providers.trim()) {
          Access.Providers = providers
            .split(",")
            .map((s) => s.trim())
            .filter(Boolean);
        }
      }
      const params: Values = { Limits, Access, Guard };
      if (keyId.trim()) params.Key = keyId.trim();
      onSubmitParams(params);
    } catch (error) {
      setLocalError(
        error instanceof Error ? error.message : "Check the JSON values.",
      );
    }
  }

  return (
    <form autoComplete="off" onSubmit={handleSubmit}>
      <p className="dialog-help">{operations["policy.set"].help}</p>
      <div className="heading">
        <label className="grow">
          <span>Virtual key ID (optional — blank for workspace policy)</span>
          <input
            name="Key?"
            spellCheck={false}
            placeholder="Leave blank for workspace default"
            value={keyId}
            onChange={(e) => setKeyId(e.target.value)}
          />
        </label>
        <div
          className="segmented-inline"
          role="group"
          aria-label="Policy editor mode"
        >
          <button
            type="button"
            className={!advanced ? "seg-btn seg-btn-active" : "seg-btn"}
            aria-pressed={!advanced}
            onClick={() => setAdvanced(false)}
          >
            Guided
          </button>
          <button
            type="button"
            className={advanced ? "seg-btn seg-btn-active" : "seg-btn"}
            aria-pressed={advanced}
            onClick={() => setAdvanced(true)}
          >
            Advanced JSON
          </button>
        </div>
      </div>

      {!advanced ? (
        <>
          <div className="form-grid-3">
            <label>
              <span>Budget (micro-USD)</span>
              <input
                type="number"
                min={0}
                value={budget}
                onChange={(e) => setBudget(e.target.value)}
              />
            </label>
            <label>
              <span>Requests / min (RPM)</span>
              <input
                type="number"
                min={0}
                value={rpm}
                onChange={(e) => setRpm(e.target.value)}
              />
            </label>
            <label>
              <span>Concurrency</span>
              <input
                type="number"
                min={0}
                value={concurrency}
                onChange={(e) => setConcurrency(e.target.value)}
              />
            </label>
          </div>
          <div className="form-grid-2">
            <label>
              <span>Request cap (optional)</span>
              <input
                type="number"
                min={0}
                placeholder="Unlimited"
                value={requestsCap}
                onChange={(e) => setRequestsCap(e.target.value)}
              />
            </label>
            <label>
              <span>Token cap (optional)</span>
              <input
                type="number"
                min={0}
                placeholder="Unlimited"
                value={tokensCap}
                onChange={(e) => setTokensCap(e.target.value)}
              />
            </label>
          </div>
          <div className="form-grid-2">
            <label>
              <span>Allowed models, comma-separated (optional)</span>
              <input
                spellCheck={false}
                placeholder="coding-primary, fast-triage"
                value={models}
                onChange={(e) => setModels(e.target.value)}
              />
            </label>
            <label>
              <span>Allowed providers, comma-separated (optional)</span>
              <input
                spellCheck={false}
                placeholder="openai, anthropic"
                value={providers}
                onChange={(e) => setProviders(e.target.value)}
              />
            </label>
          </div>
          <label>
            <span>Content and tool rules (JSON)</span>
            <textarea
              className="code-input"
              spellCheck={false}
              value={guardJson}
              onChange={(e) => setGuardJson(e.target.value)}
            />
          </label>
        </>
      ) : (
        <>
          <label>
            <span>Limits (JSON)</span>
            <textarea
              className="code-input"
              spellCheck={false}
              value={limitsJson}
              onChange={(e) => setLimitsJson(e.target.value)}
            />
          </label>
          <label>
            <span>Access rules (JSON)</span>
            <textarea
              className="code-input"
              spellCheck={false}
              value={accessJson}
              onChange={(e) => setAccessJson(e.target.value)}
            />
          </label>
          <label>
            <span>Content and tool rules (JSON)</span>
            <textarea
              className="code-input"
              spellCheck={false}
              value={guardJson}
              onChange={(e) => setGuardJson(e.target.value)}
            />
          </label>
        </>
      )}

      <label className="field-check">
        <span>Replace the selected policy</span>
        <input
          type="checkbox"
          required
          checked={confirmed}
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
          Cancel
        </button>
        <button className="primary" disabled={pending}>
          Replace policy
        </button>
      </div>
    </form>
  );
}

function RowInspector({
  row,
  page,
  permissions,
  onOpen,
}: {
  row: Values;
  page: Page;
  permissions: string[];
  onOpen: (view: DialogView) => void;
}) {
  const safe = redactValue(row);
  const scalars = Object.entries(safe).filter(
    ([, v]) => v === null || typeof v !== "object",
  );
  const versions =
    page === "Virtual keys" ? asArray<Values>(safe.Versions) : [];
  const isChildKey = Boolean(safe.ParentID);

  return (
    <div className="section-stack">
      {page === "Virtual keys" && (
        <div className="row">
          {keyActions
            .filter((action) => {
              if (!canOperate(action, permissions)) return false;
              if (
                isChildKey &&
                [
                  "key.update",
                  "key.rotate",
                  "key.schedule",
                  "key.cancel",
                ].includes(action)
              ) {
                return false;
              }
              return true;
            })
            .map((action) => (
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
                {operations[action].title}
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
          <h3>Key versions ({versions.length})</h3>
          <div className="version-list">
            {versions.map((ver, idx) => {
              const verId = String(ver.ID ?? idx);
              const revoked = Boolean(
                ver.RevokedAt && !String(ver.RevokedAt).startsWith("0001-"),
              );
              return (
                <div className="version-row" key={verId}>
                  <span className="cell-mono">{verId}</span>
                  <div className="row">
                    <Badge
                      tone={revoked ? BadgeTone.Danger : BadgeTone.Success}
                    >
                      {revoked ? "Revoked" : "Active"}
                    </Badge>
                    {!revoked && canOperate("key.revoke", permissions) && (
                      <button
                        type="button"
                        className="danger-subtle small"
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
                        Revoke version
                      </button>
                    )}
                  </div>
                </div>
              );
            })}
          </div>
        </div>
      )}
      <RawJsonDetails value={row} summary="View raw JSON" />
    </div>
  );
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

function title(view: DialogView) {
  if ("row" in view) return String(view.row.Name || view.row.ID || view.page);
  if ("action" in view)
    return view.initial?.Title ?? operations[view.action].title;
  if (oneTime(view.method)) return "Copy your token now";
  return view.method === "config.apply" || view.applied
    ? "Result"
    : operations[view.method].title;
}

interface Props {
  view: DialogView;
  session: Session;
  permissions: string[];
  onOpen: (view: DialogView) => void;
  onClose: () => void;
  onRefresh: () => void;
  onReset: (message?: string) => void;
}

export function OperationDialog({
  view,
  session,
  permissions,
  onOpen,
  onClose,
  onRefresh,
  onReset,
}: Props) {
  const dialog = useRef<HTMLDialogElement>(null);
  const active = useRef<AbortController | null>(null);
  const [notice, setNotice] = useState("");
  const [pending, setPending] = useState(false);
  const confirmation = "result" in view && view.confirmation;

  useLayoutEffect(() => {
    const node = dialog.current!;
    node.showModal();
    return () => {
      active.current?.abort();
      node.close();
    };
  }, []);

  useLayoutEffect(() => {
    setNotice("");
    const target = dialog.current?.querySelector<HTMLElement>(
      "form input, form select, form textarea, form button.primary, form button.danger, #confirm",
    );
    (target ?? dialog.current?.querySelector("button"))?.focus();
  }, [view]);

  async function perform(method: Method, params: Values) {
    if (active.current) return;
    const controller = new AbortController();
    active.current = controller;
    setPending(true);
    setNotice("");
    try {
      const result = await execute(session, method, params, controller.signal);
      if (controller.signal.aborted) return;
      if (method === "session.revoke" && params.ID === session.ID)
        return onReset();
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
      if (!next && needsRefresh(method)) onRefresh();
    } catch (error) {
      if (controller.signal.aborted) return;
      if (error instanceof ManagementError && error.code === "unauthenticated")
        onReset(friendly(error));
      else setNotice(friendly(error));
    } finally {
      active.current = null;
      if (!controller.signal.aborted) setPending(false);
    }
  }

  function submit(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!("action" in view)) return;
    const op = operationFor(view.action);
    try {
      const form = new FormData(event.currentTarget);
      const params = inputFor(op, form);
      void perform(
        op.action ?? view.action,
        view.action === "model.set" && view.initial
          ? changedModel(params, view.initial, form)
          : view.action === "provider.set" && view.initial?.Connection
            ? presetProvider(params, view.initial)
            : params,
      );
    } catch (error) {
      setNotice(error instanceof Error ? error.message : "Check your input.");
    }
  }

  const statusFeedback = pending ? (
    <p className="notice notice-info" role="status">
      Waiting for a response…
    </p>
  ) : notice ? (
    <p className="notice" role="alert">
      {notice}
    </p>
  ) : null;

  return (
    <dialog
      ref={dialog}
      className={isWide(view) ? "dialog-wide" : undefined}
      aria-labelledby="modal-title"
      onClose={onClose}
    >
      <div className="dialog-header">
        <h2 id="modal-title">{title(view)}</h2>
        <button
          id="close"
          type="button"
          className="ghost small"
          aria-label="Close"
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
            permissions={permissions}
            onOpen={onOpen}
          />
        )}
        {"action" in view &&
          (view.action === "alias.set" ? (
            <AliasRouteBuilder
              initial={view.initial}
              pending={pending}
              statusFeedback={statusFeedback}
              onCancel={() => dialog.current?.close()}
              onSubmitParams={(params) => void perform("alias.set", params)}
            />
          ) : view.action === "credential.set" ? (
            <CredentialForm
              initial={view.initial}
              pending={pending}
              statusFeedback={statusFeedback}
              onCancel={() => dialog.current?.close()}
              onSubmitParams={(params) =>
                void perform("credential.set", params)
              }
            />
          ) : view.action === "account.connect" ? (
            <ConnectAccountForm
              session={session}
              initial={view.initial}
              pending={pending}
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
              initial={view.initial}
              pending={pending}
              statusFeedback={statusFeedback}
              onCancel={() => dialog.current?.close()}
              onSubmitParams={(params) => void perform("policy.set", params)}
            />
          ) : (
            <form key={view.action} autoComplete="off" onSubmit={submit}>
              {operationFor(view.action).help && (
                <p className="dialog-help">{operationFor(view.action).help}</p>
              )}
              {operationFor(view.action).fields.map((field) => (
                <Input
                  key={field[0]}
                  field={field}
                  initial={view.initial?.[field[0]]}
                />
              ))}
              {statusFeedback}
              <div className="dialog-footer">
                <button
                  type="button"
                  className="secondary"
                  disabled={pending}
                  onClick={() => dialog.current?.close()}
                >
                  Cancel
                </button>
                <button
                  className={
                    destructiveMethods.has(view.action) ? "danger" : "primary"
                  }
                  disabled={pending}
                >
                  {operations[view.action].title}
                </button>
              </div>
            </form>
          ))}
        {"result" in view && (
          <>
            <div className="result-meta">
              <Badge mono>Request ID {view.result.id || "unavailable"}</Badge>
            </div>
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
                  Cancel
                </button>
                <button
                  id="confirm"
                  type="button"
                  className="primary"
                  disabled={pending}
                  onClick={() =>
                    perform(confirmation.method, confirmation.params)
                  }
                >
                  {confirmLabels[confirmation.method]}
                </button>
              </div>
            )}
          </>
        )}
      </div>
    </dialog>
  );
}
