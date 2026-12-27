// SPDX-License-Identifier: Apache-2.0
import {
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type SubmitEvent,
} from "react";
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
  pageLabel,
  presetProvider,
  type Action,
  type Field,
  type Page,
  type Result,
  type Session,
  type Values,
} from "./operations";
import { t } from "./i18n";
import { ResultContent } from "./result";
import { Badge, RawJsonDetails } from "./ui";

type Method = Action | "config.apply";
interface Confirmation {
  method: "config.apply" | "config.rollback" | "backup.restore";
  params: Values;
}
export type DialogView =
  | { row: Values; page: Page }
  | {
      action: Action;
      initial?: Record<string, string>;
      // Called with the submitted input after the request succeeds, for page
      // state that a workspace refresh does not load again.
      onSuccess?: (params: Values) => void;
    }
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
  field: [key, label, kind = "text", preset],
  initial,
}: {
  field: Field;
  initial?: string;
}) {
  const optional = key.endsWith("?");
  const title = optional ? t("form.optional", { label: t(label) }) : t(label);
  const props = {
    name: key,
    required: !optional,
    spellCheck: false,
    defaultValue: initial ?? preset,
  };
  if (kind === "check") {
    return (
      <label className="field-check">
        <span>{title}</span>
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
      <span>{title}</span>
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
      setLocalError(t("aliasForm.checkName"));
      return;
    }
    const built: Values[] = [];
    for (let i = 0; i < routes.length; i++) {
      const r = routes[i];
      const pooled = r.Target === RouteTarget.Pool;
      const target = r[r.Target].trim();
      if (!target || !r.Model.trim()) {
        setLocalError(
          t("dialog.routeIncomplete", {
            number: i + 1,
            target: t(pooled ? "dialog.routePool" : "dialog.routeProvider"),
          }),
        );
        return;
      }
      const ctx = Number(r.Context.trim() || defaultContext[r.Target]);
      if (!Number.isSafeInteger(ctx) || ctx < 0) {
        setLocalError(t("aliasForm.routeNeedsAWholeNumber", { number: i + 1 }));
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
          setLocalError(
            t("aliasForm.removeEmptyEntriesInRoute", { number: i + 1 }),
          );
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
        t("aliasForm.routingRulePrefersModelKeep", {
          name: String(orphaned.Name),
          model: String(orphaned.Model),
        }),
      );
      return;
    }
    onSubmitParams({ ...stored, Name: trimmedName, Routes: built });
  }

  return (
    <form autoComplete="off" onSubmit={handleSubmit}>
      <label>
        <span>{t("aliasForm.aliasName")}</span>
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
                  {index === 0
                    ? t("common.n1Primary")
                    : t("aliasForm.fallback", { number: index + 1 })}
                </Badge>
              </div>
              <div className="row">
                {index > 0 && (
                  <button
                    type="button"
                    className="ghost small"
                    onClick={() => moveRoute(index, -1)}
                  >
                    {t("aliasForm.moveUp")}
                  </button>
                )}
                {index < routes.length - 1 && (
                  <button
                    type="button"
                    className="ghost small"
                    onClick={() => moveRoute(index, 1)}
                  >
                    {t("aliasForm.moveDown")}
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
                    {t("aliasForm.remove")}
                  </button>
                )}
              </div>
            </div>
            <div className="form-grid-2">
              <label>
                <span>{t("aliasForm.routeTo")}</span>
                <select
                  value={route.Target}
                  onChange={(e) =>
                    retarget(index, route, e.target.value as RouteTarget)
                  }
                >
                  <option value={RouteTarget.Provider}>
                    {t("common.provider")}
                  </option>
                  <option value={RouteTarget.Pool}>
                    {t("aliasForm.accountPool")}
                  </option>
                </select>
              </label>
              {route.Target === RouteTarget.Pool ? (
                <label>
                  <span>{t("aliasForm.poolName")}</span>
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
                  <span>{t("aliasForm.providerName")}</span>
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
                <span>{t("aliasForm.upstreamModel")}</span>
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
                  <span>{t("aliasForm.providerKeyNameOptional")}</span>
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
                    ? t("aliasForm.contextLimitInTokens0")
                    : t("aliasForm.contextLimitInTokens")}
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
                <span>{t("aliasForm.inputUsdPerTokenOptional")}</span>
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
                <span>{t("aliasForm.outputUsdPerTokenOptional")}</span>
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
                <span>{t("aliasForm.featuresCommaSeparatedOptional")}</span>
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
                <span>{t("aliasForm.thisModelIsFreeOptional")}</span>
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
          {t("aliasForm.addFallbackRoute")}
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
          {t("common.cancel")}
        </button>
        <button className="primary" disabled={pending}>
          {t("common.bindAlias")}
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
        error instanceof Error
          ? error.message
          : t("credentialForm.checkYourInput"),
      );
    }
  }

  return (
    <form autoComplete="off" onSubmit={handleSubmit}>
      <p className="dialog-help">{helpOf("credential.set")}</p>
      <div className="form-grid-2">
        <Input
          field={["Provider", "field.providerName"]}
          initial={initial?.Provider}
        />
        <Input field={["Name", "common.name"]} initial={initial?.Name} />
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
          />
        </label>
      )}
      <details className="raw-details">
        <summary>{t("credentialForm.optionalAccountQuotaGroupAnd")}</summary>
        <div className="section-stack">
          <div className="form-grid-2">
            <Input
              field={["Account?", "field.upstreamAccount"]}
              initial={initial?.["Account?"]}
            />
            <Input
              field={["QuotaGroup?", "field.sharedQuotaGroup"]}
              initial={initial?.["QuotaGroup?"]}
            />
          </div>
          <Input
            field={["Users?", "field.allowedUserIdsCommaSeparated", "list"]}
            initial={initial?.["Users?"]}
          />
          <Input
            field={["Keys?", "field.allowedVirtualKeyIdsComma", "list"]}
            initial={initial?.["Keys?"]}
          />
          <Input
            field={["Models?", "field.allowedModelsCommaSeparated", "list"]}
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
          {t("common.cancel")}
        </button>
        <button className="primary" disabled={pending}>
          {t("credentialForm.saveProviderKey")}
        </button>
      </div>
    </form>
  );
}

/** The inputs of the policy form. */
interface PolicyDraft {
  Budget: string;
  RPM: string;
  Concurrency: string;
  Requests: string;
  Tokens: string;
  Models: string;
  Providers: string;
  Limits: string;
  Access: string;
  Guard: string;
}

const guidedLimits = [
  "Budget",
  "RPM",
  "Concurrency",
  "Requests",
  "Tokens",
] as const;
const guidedLists = ["Models", "Providers"] as const;

function policyDraft(stored: Values): PolicyDraft {
  const limits = asRecord(stored.Limits);
  const access = asRecord(stored.Access);
  // Zero is no limit, which the form shows as an empty input.
  const limit = (name: string) => (limits[name] ? String(limits[name]) : "");
  const list = (name: string) => asArray<string>(access[name]).join(", ");
  return {
    Budget: limit("Budget"),
    RPM: limit("RPM"),
    Concurrency: limit("Concurrency"),
    Requests: limit("Requests"),
    Tokens: limit("Tokens"),
    Models: list("Models"),
    Providers: list("Providers"),
    Limits: JSON.stringify(limits, null, 2),
    Access: JSON.stringify(access, null, 2),
    // A guard pattern can contain the text that it matches, so the form never
    // shows the stored rules. An empty input keeps them.
    Guard: "",
  };
}

/** The message for an input that cannot be applied. */
function inputError(error: unknown): string {
  // `JSON.parse` throws the English text of the engine.
  return error instanceof Error && !(error instanceof SyntaxError)
    ? error.message
    : t("policyForm.checkTheJsonValues");
}

/** Reads the stored record that `policy.set` replaces. */
async function readPolicy(
  session: Session,
  key: string,
  signal: AbortSignal,
): Promise<Values> {
  const { data } = await execute(
    session,
    "policy.get",
    key ? { Key: key } : {},
    signal,
  );
  const reply = asRecord(data);
  // The workspace policy is the first inherited layer.
  const stored = key ? reply.Direct : asArray(reply.Inherited)[0];
  // Without the record, a submission would reset each field that the person
  // did not change.
  if (!stored || typeof stored !== "object") {
    throw Error("policy.get returned no stored policy");
  }
  return stored as Values;
}

/**
 * Checks the inputs that the person changed and returns how to apply them to
 * the stored record. `policy.set` replaces the whole record, so each other field
 * keeps its stored value, also a field that the form does not show.
 */
function policyChange(
  draft: PolicyDraft,
  initial: PolicyDraft,
  advanced: boolean,
): (stored: Values) => Values {
  const changed = (field: keyof PolicyDraft) => draft[field] !== initial[field];
  const Guard = draft.Guard.trim()
    ? (JSON.parse(draft.Guard) as Values)
    : undefined;
  let apply: (stored: Values) => Values;
  if (advanced) {
    const parsed: Values = {};
    for (const field of ["Limits", "Access"] as const) {
      if (changed(field)) parsed[field] = JSON.parse(draft[field] || "{}");
    }
    apply = (stored) => ({ ...stored, ...parsed });
  } else {
    const limits: [string, number | undefined][] = [];
    for (const field of guidedLimits) {
      if (!changed(field)) continue;
      const raw = draft[field].trim();
      const value = raw === "" ? undefined : Number(raw);
      if (value !== undefined && (!Number.isSafeInteger(value) || value < 0))
        throw Error(t("policyForm.enterAWholeNumberFor", { field }));
      limits.push([field, value]);
    }
    const lists: [string, string[] | undefined][] = guidedLists
      .filter(changed)
      .map((field) => [
        field,
        draft[field].trim()
          ? draft[field]
              .split(",")
              .map((s) => s.trim())
              .filter(Boolean)
          : undefined,
      ]);
    // JSON omits an undefined value, which removes the limit or restriction.
    apply = (stored) => ({
      ...stored,
      Limits: { ...asRecord(stored.Limits), ...Object.fromEntries(limits) },
      Access: { ...asRecord(stored.Access), ...Object.fromEntries(lists) },
    });
  }
  return (stored) => ({ ...apply(stored), ...(Guard && { Guard }) });
}

function PolicyForm({
  session,
  initial,
  pending,
  statusFeedback,
  onCancel,
  onSubmitParams,
}: {
  session: Session;
  initial?: Record<string, string>;
  pending: boolean;
  statusFeedback: React.ReactNode;
  onCancel: () => void;
  onSubmitParams: (params: Values) => void;
}) {
  const [advanced, setAdvanced] = useState(false);
  const [keyId, setKeyId] = useState(initial?.["Key?"] ?? "");
  // The key whose policy the form edits. It follows the input when the person
  // leaves it, so that a partly typed ID is not requested.
  const [target, setTarget] = useState(keyId.trim());
  const [loaded, setLoaded] = useState<{
    key: string;
    stored: Values;
    draft: PolicyDraft;
  }>();
  const [loadError, setLoadError] = useState("");
  const [reading, setReading] = useState(false);
  const [confirmed, setConfirmed] = useState(false);
  const [localError, setLocalError] = useState("");
  // Cancels the reads of the shown policy when the key changes or the form
  // closes, so that a late reply changes and submits nothing.
  const reader = useRef<AbortController | null>(null);

  useEffect(() => {
    const controller = new AbortController();
    reader.current = controller;
    setLoaded(undefined);
    setLoadError("");
    setLocalError("");
    setReading(false);
    readPolicy(session, target, controller.signal).then(
      (stored) => {
        if (controller.signal.aborted) return;
        setLoaded({ key: target, stored, draft: policyDraft(stored) });
      },
      (error) => {
        if (!controller.signal.aborted) setLoadError(friendly(error));
      },
    );
    return () => controller.abort();
  }, [target]);

  const ready = loaded?.key === target ? loaded : undefined;
  // An empty stored list denies everything, which an empty input cannot show.
  const listPlaceholder = (name: string, example: string) => {
    const list = asRecord(ready?.stored.Access)[name];
    return Array.isArray(list) && list.length === 0
      ? t("keys.grantsNothing")
      : example;
  };

  function input(field: keyof PolicyDraft) {
    return {
      value: ready?.draft[field] ?? "",
      onChange: (e: { target: { value: string } }) => {
        const { value } = e.target;
        setLoaded(
          (current) =>
            current && {
              ...current,
              draft: { ...current.draft, [field]: value },
            },
        );
      },
    };
  }

  async function handleSubmit(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault();
    setLocalError("");
    const key = keyId.trim();
    // Enter can submit from the key input. Show that policy first.
    if (key !== target) return setTarget(key);
    const controller = reader.current;
    if (!ready || reading || !controller) return;
    if (!confirmed) {
      setLocalError(t("policyForm.checkReplaceTheSelectedPolicy"));
      return;
    }
    let change: (stored: Values) => Values;
    try {
      const shown = policyDraft(ready.stored);
      change = policyChange(ready.draft, shown, advanced);
    } catch (error) {
      setLocalError(inputError(error));
      return;
    }
    setReading(true);
    try {
      // Read again, so that an unchanged field keeps a value that another
      // operator stored while the form was open.
      const stored = await readPolicy(session, key, controller.signal);
      if (controller.signal.aborted) return;
      const params = change(stored);
      // The record of the workspace policy must not name another target.
      if (key) params.Key = key;
      else {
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
        <label className="grow">
          <span>{t("policyForm.virtualKeyIdOptionalBlank")}</span>
          <input
            name="Key?"
            spellCheck={false}
            placeholder={t("policyForm.leaveBlankForWorkspaceDefault")}
            value={keyId}
            readOnly={pending || reading}
            onChange={(e) => setKeyId(e.target.value)}
            onBlur={() => setTarget(keyId.trim())}
          />
        </label>
        <div
          className="segmented-inline"
          role="group"
          aria-label={t("policyForm.policyEditorMode")}
        >
          <button
            type="button"
            className={!advanced ? "seg-btn seg-btn-active" : "seg-btn"}
            aria-pressed={!advanced}
            onClick={() => setAdvanced(false)}
          >
            {t("policyForm.guided")}
          </button>
          <button
            type="button"
            className={advanced ? "seg-btn seg-btn-active" : "seg-btn"}
            aria-pressed={advanced}
            onClick={() => setAdvanced(true)}
          >
            {t("policyForm.advancedJson")}
          </button>
        </div>
      </div>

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
            <span>{t("policyForm.contentAndToolRulesJson")}</span>
            <textarea
              className="code-input"
              spellCheck={false}
              placeholder={t("policyForm.leaveBlankToKeepTheStoredRules")}
              {...input("Guard")}
            />
          </label>
        </>
      ) : (
        <>
          <label>
            <span>{t("policyForm.limitsJson")}</span>
            <textarea
              className="code-input"
              spellCheck={false}
              {...input("Limits")}
            />
          </label>
          <label>
            <span>{t("policyForm.accessRulesJson")}</span>
            <textarea
              className="code-input"
              spellCheck={false}
              {...input("Access")}
            />
          </label>
          <label>
            <span>{t("policyForm.contentAndToolRulesJson")}</span>
            <textarea
              className="code-input"
              spellCheck={false}
              placeholder={t("policyForm.leaveBlankToKeepTheStoredRules")}
              {...input("Guard")}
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
        <button className="primary" disabled={pending || reading || !ready}>
          {t("common.replacePolicy")}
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
                      {revoked ? t("common.revoked") : t("common.active")}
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
      <RawJsonDetails value={row} summary={t("dialog.viewRawJson")} />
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

function helpOf(action: Action) {
  const { help } = operationFor(action);
  return help && t(help);
}

function title(view: DialogView) {
  if ("row" in view)
    return String(view.row.Name || view.row.ID || pageLabel(view.page));
  if ("action" in view)
    return view.initial?.Title ?? t(operations[view.action].title);
  if (oneTime(view.method)) return t("dialog.copyYourTokenNow");
  return view.method === "config.apply" || view.applied
    ? t("dialog.result")
    : t(operations[view.method].title);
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
      setNotice(
        error instanceof Error ? error.message : t("dialog.checkYourInput"),
      );
    }
  }

  const statusFeedback = pending ? (
    <p className="notice notice-info" role="status">
      {t("dialog.waitingForAResponse")}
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
          aria-label={t("dialog.close")}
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
              session={session}
              initial={view.initial}
              pending={pending}
              statusFeedback={statusFeedback}
              onCancel={() => dialog.current?.close()}
              onSubmitParams={(params) => void perform("policy.set", params)}
            />
          ) : (
            <form key={view.action} autoComplete="off" onSubmit={submit}>
              {helpOf(view.action) && (
                <p className="dialog-help">{helpOf(view.action)}</p>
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
                  {t("common.cancel")}
                </button>
                <button
                  className={
                    destructiveMethods.has(view.action) ? "danger" : "primary"
                  }
                  disabled={pending}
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
                  disabled={pending}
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
