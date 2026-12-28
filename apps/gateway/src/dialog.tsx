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
  modelIdentity,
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
import {
  isKeyVersionActive,
  useVirtualKeyClock,
  virtualKeysById,
  virtualKeyStatus,
  VirtualKeyStatus,
} from "./virtual-key-lifecycle";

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

const keyActions: { action: Action; requiresActivePrimary?: boolean }[] = [
  { action: "policy.get" },
  { action: "key.derive", requiresActivePrimary: true },
  { action: "key.update", requiresActivePrimary: true },
  { action: "key.rotate", requiresActivePrimary: true },
  { action: "key.schedule", requiresActivePrimary: true },
  { action: "key.cancel", requiresActivePrimary: true },
  { action: "key.revoke" },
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
  readOnly,
}: {
  field: Field;
  initial?: string;
  readOnly?: boolean;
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
          readOnly={readOnly}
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
  id: number;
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

function emptyRoute(id: number): RouteDraft {
  return {
    id,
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

function routeDraft(route: Values, id: number): RouteDraft {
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
    id,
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

// The pool selects the account, so its route cannot set these fields.
const providerFields = [
  "Provider",
  "Key",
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
  validationField,
  onCancel,
  onSubmitParams,
}: {
  initial?: Record<string, string>;
  pending: boolean;
  statusFeedback: React.ReactNode;
  validationField?: string;
  onCancel: () => void;
  onSubmitParams: (params: Values) => void;
}) {
  const nextRouteId = useRef(0);
  const submittedRouteIds = useRef<number[]>([]);
  const [name, setName] = useState(initial?.Name ?? "");
  // The alias as stored before this edit. alias.set replaces the whole alias, so
  // the submission carries every setting that the form does not show.
  const [stored] = useState(() =>
    asRecord(initial?.Alias ? JSON.parse(initial.Alias) : {}),
  );
  const [routes, setRoutes] = useState<RouteDraft[]>(() => {
    const drafts = asArray(stored.Routes);
    return drafts.length
      ? drafts.map((route) => routeDraft(route, nextRouteId.current++))
      : [emptyRoute(nextRouteId.current++)];
  });
  const [localError, setLocalError] = useState("");
  const routeField = validationField?.match(/^\/Routes\/(\d+)\/([^/]+)$/);
  const submittedRouteId = routeField
    ? submittedRouteIds.current[Number(routeField[1])]
    : undefined;
  const validatedRoute = routes.find((route) => route.id === submittedRouteId);
  const invalidField = routeField?.[2];
  const hidesRouteError =
    routeField &&
    (!validatedRoute ||
      (invalidField !== undefined &&
        providerFields.includes(invalidField) &&
        validatedRoute.Target !== RouteTarget.Provider) ||
      (invalidField === "Pool" && validatedRoute.Target !== RouteTarget.Pool));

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
    submittedRouteIds.current = routes.map((route) => route.id);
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
          <fieldset className="route-builder-card" key={route.id}>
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
          onClick={() =>
            setRoutes((curr) => [...curr, emptyRoute(nextRouteId.current++)])
          }
        >
          {t("aliasForm.addFallbackRoute")}
        </button>
      </div>
      {localError && (
        <p className="notice" role="alert">
          {localError}
        </p>
      )}
      {!hidesRouteError && statusFeedback}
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

/** The edits of one object of the policy, which both editor modes show. */
interface ObjectEdit {
  /** The JSON that replaces the stored object. Without it, that object stays. */
  json?: string;
  /** The guided inputs that changed after `json` and apply on top of it. */
  inputs: Partial<Record<GuidedField, string>>;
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
const prettyJson = (value: unknown) => JSON.stringify(value, null, 2);

/** Checks numeric limits, including amounts inside budget windows. */
function hasUnsafeLimit(value: unknown): boolean {
  if (typeof value === "number") return !Number.isSafeInteger(value);
  return (
    value !== null &&
    typeof value === "object" &&
    Object.values(value).some(hasUnsafeLimit)
  );
}

function parsePolicyObject(
  field: keyof typeof policyObjectLabels,
  json: string,
): Values {
  let value: unknown;
  try {
    value = JSON.parse(json || "{}");
  } catch {
    // Use the same localized guidance for syntax and shape errors.
  }
  const record = asRecord(value);
  const label = t(policyObjectLabels[field]);
  if (record !== value)
    throw Error(t("policyForm.enterAJsonObjectFor", { label }));
  if (field === "Limits" && hasUnsafeLimit(record)) {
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

/** Checks a guided input and returns its value. `undefined` removes it. */
function inputValue(field: GuidedField, text: string) {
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
  const value = Number(raw);
  if (!Number.isSafeInteger(value) || value < 0)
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
  const inputs = Object.entries(edit.inputs) as [GuidedField, string][];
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
  // Why the other editor mode did not open. It shows next to the mode buttons,
  // because the end of the form can be out of view.
  const [modeError, setModeError] = useState("");
  // Cancels the reads of the shown policy when the key changes or the form
  // closes, so that a late reply changes and submits nothing.
  const reader = useRef<AbortController | null>(null);

  useEffect(() => {
    const controller = new AbortController();
    reader.current = controller;
    setLoaded(undefined);
    setLoadError("");
    setLocalError("");
    setModeError("");
    setReading(false);
    readPolicy(session, target, controller.signal).then(
      (stored) => {
        if (controller.signal.aborted) return;
        setLoaded({ key: target, stored, draft: emptyDraft() });
      },
      (error) => {
        if (!controller.signal.aborted) setLoadError(friendly(error));
      },
    );
    return () => controller.abort();
  }, [target]);

  const ready = loaded?.key === target ? loaded : undefined;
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
    setLoaded(
      (current) => current && { ...current, draft: change(current.draft) },
    );
  }

  function input(field: GuidedField) {
    const object = objectOf(field);
    const under = inputText(underInputs(object), field);
    return {
      value: ready?.draft[object].inputs[field] ?? under,
      onChange: (e: { target: { value: string } }) => {
        const { value } = e.target;
        edit((draft) => {
          const { [field]: _, ...others } = draft[object].inputs;
          // An input that shows its earlier value again is not a change.
          const inputs =
            value === under ? others : { ...others, [field]: value };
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
    if (next === advanced) return;
    setLocalError("");
    setModeError("");
    if (ready) {
      const draft = { ...ready.draft };
      try {
        for (const object of policyObjects) {
          const stored = ready.stored[object];
          if (!next) draft[object] = commitTyped(stored, draft[object]);
          editedObject(object, stored, draft[object]);
        }
      } catch (error) {
        setModeError(inputError(error));
        return;
      }
      edit(() => draft);
    }
    setAdvanced(next);
  }

  async function handleSubmit(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault();
    setLocalError("");
    setModeError("");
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
      change = policyChange(ready.draft, ready.stored);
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
            onClick={() => switchMode(false)}
          >
            {t("policyForm.guided")}
          </button>
          <button
            type="button"
            className={advanced ? "seg-btn seg-btn-active" : "seg-btn"}
            aria-pressed={advanced}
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
  virtualKeys,
  permissions,
  onOpen,
}: {
  row: Values;
  page: Page;
  virtualKeys?: readonly Values[];
  permissions: string[];
  onOpen: (view: DialogView) => void;
}) {
  const keys = page === "Virtual keys" ? (virtualKeys ?? [row]) : [];
  const byId = virtualKeysById(keys);
  const key = byId.get(String(row.ID ?? ""));
  const keyTime = useVirtualKeyClock(keys);
  const activePrimary =
    key &&
    !key.ParentID &&
    virtualKeyStatus(key, byId, keyTime) === VirtualKeyStatus.Active;
  const inspected = key ?? row;
  const safe = redactValue(inspected);
  const scalars = Object.entries(safe).filter(
    ([, v]) => v === null || typeof v !== "object",
  );
  const versions =
    page === "Virtual keys" ? asArray<Values>(safe.Versions) : [];

  return (
    <div className="section-stack">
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
  virtualKeys?: readonly Values[];
  permissions: string[];
  onOpen: (view: DialogView) => void;
  onClose: () => void;
  onRefresh: () => void;
  onReset: (message?: string) => void;
}

interface PendingOperation {
  controller: AbortController;
  blocksDismissal: boolean;
}

export function OperationDialog({
  view,
  session,
  virtualKeys,
  permissions,
  onOpen,
  onClose,
  onRefresh,
  onReset,
}: Props) {
  const dialog = useRef<HTMLDialogElement>(null);
  const active = useRef<PendingOperation | null>(null);
  const [notice, setNotice] = useState<string | ManagementError>("");
  const [pendingOperation, setPendingOperation] =
    useState<PendingOperation | null>(null);
  const pending = pendingOperation !== null;
  const confirmation = "result" in view && view.confirmation;

  useLayoutEffect(() => {
    const node = dialog.current!;
    node.showModal();
    return () => {
      active.current?.controller.abort();
      node.close();
    };
  }, []);

  useLayoutEffect(() => {
    setNotice("");
    const target = dialog.current?.querySelector<HTMLElement>(
      "form input:not([readonly]), form select, form textarea, form button.primary, form button.danger, #confirm",
    );
    (target ?? dialog.current?.querySelector("button"))?.focus();
  }, [view]);

  // Only **Edit** of a catalog model prefills model.set.
  const editsModel =
    "action" in view && view.action === "model.set" && Boolean(view.initial);

  async function perform(method: Method, params: Values) {
    if (active.current) return;
    const controller = new AbortController();
    const request = { controller, blocksDismissal: canCommit(method, params) };
    active.current = request;
    setPendingOperation(request);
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
      else
        setNotice(error instanceof ManagementError ? error : friendly(error));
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
      {typeof notice === "string" ? notice : notice.message}
    </p>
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
              validationField={
                notice instanceof ManagementError ? notice.field : undefined
              }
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
              {editsModel ? (
                <p className="dialog-help">{t("action.modelEditHelp")}</p>
              ) : (
                helpOf(view.action) && (
                  <p className="dialog-help">{helpOf(view.action)}</p>
                )
              )}
              {operationFor(view.action).fields.map((field) => (
                <Input
                  key={field[0]}
                  field={field}
                  initial={view.initial?.[field[0]]}
                  readOnly={editsModel && modelIdentity.includes(field[0])}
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
