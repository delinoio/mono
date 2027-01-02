// SPDX-License-Identifier: Apache-2.0
import {
  useId,
  useLayoutEffect,
  useRef,
  useState,
  type SubmitEvent,
} from "react";
import { asArray, asRecord, BadgeTone, sameValue } from "./format";
import { attemptOrder, candidateWeight } from "./alias-route-order";
import { type Values } from "./operations";
import { t } from "./i18n";
import { Badge } from "./ui";

enum RouteTarget {
  Provider = "Provider",
  Pool = "Pool",
}

enum RouteFocusControl {
  Up = "Up",
  Down = "Down",
  Target = "Target",
}

enum AliasField {
  Name = "Name",
  RouteTo = "RouteTo",
  Provider = "Provider",
  Pool = "Pool",
  Model = "Model",
  Context = "Context",
  Priority = "Priority",
  KeyPriority = "KeyPriority",
  Features = "Features",
}

interface LocalValidationError {
  message: string;
  // The route and control that a route validation error belongs to.
  routeId?: number;
  field?: AliasField;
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
  // True while Context holds the default for the current target, so a target
  // switch can place the new target's default. A stored or edited non-default
  // limit, including 0 for a provider route, stays with the route.
  contextDefault: boolean;
  Features: string;
  // The stored features, whether the route had a Features list, and the text
  // that the form first showed for them. A feature can contain a comma, which
  // the comma-separated text cannot tell from a separator, so an untouched
  // text submits the stored list unchanged, including an explicit empty list.
  storedFeatures: { text: string; list: string[]; explicit: boolean };
  InputUSD: string;
  OutputUSD: string;
  Free: boolean;
  // Lower numbers run first. Empty keeps the default, 0.
  Priority: string;
  KeyPriority: string;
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
    contextDefault: true,
    Features: "",
    storedFeatures: { text: "", list: [], explicit: false },
    InputUSD: "",
    OutputUSD: "",
    Free: false,
    Priority: "",
    KeyPriority: "",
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
    Priority,
    KeyPriority,
    ...hidden
  } = route;
  const features = Array.isArray(Features) ? Features.map(String) : [];
  const featuresText = features.join(", ");
  const target = Pool ? RouteTarget.Pool : RouteTarget.Provider;
  const context = Context != null ? String(Context) : "8192";
  return {
    id,
    Target: target,
    Provider: String(Provider ?? ""),
    Pool: String(Pool ?? ""),
    Key: String(Key ?? ""),
    Model: String(Model ?? ""),
    Context: context,
    contextDefault: context === defaultContext[target],
    Features: featuresText,
    storedFeatures: {
      text: featuresText,
      list: features,
      explicit: Array.isArray(Features),
    },
    InputUSD: String(InputUSD ?? ""),
    OutputUSD: String(OutputUSD ?? ""),
    Free: Boolean(Free),
    Priority: Priority != null ? String(Priority) : "",
    KeyPriority: KeyPriority != null ? String(KeyPriority) : "",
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

// Each tier stores its own rates per input threshold.
const tierRates = ["InputUSD", "OutputUSD", "CachedUSD", "CacheWriteUSD"];

/** Whether a hidden price override conflicts with a free route. */
function nonzeroPrice(value: unknown): boolean {
  if (!Array.isArray(value)) return Number(value || 0) !== 0;
  return value.some((tier) => {
    const rates = asRecord(tier);
    return tierRates.some((rate) => Number(rates[rate] || 0) !== 0);
  });
}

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

/**
 * An integer from a field: null when it is empty, undefined when it is not
 * one. Check the decimal text before conversion because `Number` rounds a
 * fraction such as `3.00000000000000001` to a whole number.
 */
function wholeNumber(value: string): number | null | undefined {
  const text = value.trim();
  if (!text) return null;
  const match = /^([+-]?)(\d+)(?:\.(\d*))?(?:[eE]([+-]?\d+))?$/.exec(text);
  if (!match) return undefined;
  const [, sign, integerPart, fraction = "", exponent = "0"] = match;
  let magnitude = BigInt(`${integerPart}${fraction}`);
  const exponentValue = Number(exponent);
  if (!Number.isSafeInteger(exponentValue)) return undefined;
  const scale = exponentValue - fraction.length;
  if (scale < 0) {
    const zeros = -scale;
    if (zeros > integerPart.length + fraction.length) {
      if (magnitude !== 0n) return undefined;
    } else {
      const divisor = 10n ** BigInt(zeros);
      if (magnitude % divisor !== 0n) return undefined;
      magnitude /= divisor;
    }
  } else if (scale > 0) {
    if (magnitude === 0n) return 0;
    // The largest safe integer has 16 digits.
    if (scale > 16) return undefined;
    magnitude *= 10n ** BigInt(scale);
  }
  if (magnitude > BigInt(Number.MAX_SAFE_INTEGER)) return undefined;
  const number = Number(magnitude);
  return sign === "-" ? -number : number;
}

/**
 * The position of each draft in the order the gateway tries the routes. The
 * route chain labels and the list on Aliases use the same order.
 */
function attemptRanks(drafts: RouteDraft[]): {
  ranks: Map<number, number>;
  weightedCandidates: Map<
    number,
    { tier: number; candidate: number; weight: number }
  >;
} {
  const ranked = drafts.map((draft) => ({
    id: draft.id,
    Priority: Number(draft.Priority.trim() || 0),
    KeyPriority:
      draft.Target === RouteTarget.Provider
        ? Number(draft.KeyPriority.trim() || 0)
        : 0,
    // A pool route drops its weight when the form submits.
    Weight: draft.Target === RouteTarget.Provider ? draft.hidden.Weight : 0,
  }));
  const ordered = attemptOrder(ranked);
  const weightedCandidates = new Map<
    number,
    { tier: number; candidate: number; weight: number }
  >();
  const candidateCounts = new Map<string, number>();
  let tier = 0;
  let previousTier = "";
  for (const item of ordered) {
    const tierKey = JSON.stringify([
      Number(item.Priority ?? 0),
      Number(item.KeyPriority ?? 0),
    ]);
    if (tierKey !== previousTier) {
      tier += 1;
      previousTier = tierKey;
    }
    const weight = candidateWeight(item, ranked);
    if (weight === null) continue;
    const candidate = (candidateCounts.get(tierKey) ?? 0) + 1;
    candidateCounts.set(tierKey, candidate);
    weightedCandidates.set(item.id, { tier, candidate, weight });
  }
  return {
    ranks: new Map(ordered.map((item, rank) => [item.id, rank])),
    weightedCandidates,
  };
}

export function AliasRouteBuilder({
  initial,
  aliases,
  pending,
  blocked,
  statusFeedback,
  validationField,
  onCancel,
  onSubmitParams,
}: {
  initial?: Record<string, string>;
  // The aliases the page lists. Unknown when the page does not list them.
  aliases?: readonly Values[];
  pending: boolean;
  blocked?: boolean;
  statusFeedback: React.ReactNode;
  validationField?: string;
  onCancel: () => void;
  onSubmitParams: (params: Values) => void;
}) {
  const nextRouteId = useRef(0);
  const submittedRouteIds = useRef<number[]>([]);
  const routeControlRefs = useRef(new Map<string, HTMLElement>());
  const routeMoveRefs = useRef(new Map<string, HTMLButtonElement>());
  const nameInput = useRef<HTMLInputElement>(null);
  const errorAlert = useRef<HTMLParagraphElement>(null);
  const pendingFocus = useRef<{
    routeId: number;
    control: RouteFocusControl;
  } | null>(null);
  const [name, setName] = useState(initial?.Name ?? "");
  // The alias as stored before this edit. alias.set replaces the whole alias, so
  // the submission carries every setting that the form does not show.
  const [stored] = useState(() =>
    asRecord(initial?.Alias ? JSON.parse(initial.Alias) : {}),
  );
  const existingNames = aliases?.map((alias) => String(alias.Name ?? ""));
  const refreshedAlias =
    initial?.Alias && aliases
      ? aliases.find((alias) => String(alias.Name ?? "") === initial.Name)
      : undefined;
  // alias.set replaces the whole alias, so a snapshot that changed in the list
  // must not replace the newer stored settings.
  const aliasChanged = Boolean(
    initial?.Alias &&
    aliases &&
    (!refreshedAlias || !sameValue(stored, refreshedAlias)),
  );
  const localOnly = Boolean(stored.LocalOnly);
  const localOnlyHelpId = useId();
  const errorId = useId();
  const [routes, setRoutes] = useState<RouteDraft[]>(() => {
    const drafts = asArray(stored.Routes);
    return drafts.length
      ? drafts.map((route) => routeDraft(route, nextRouteId.current++))
      : [emptyRoute(nextRouteId.current++)];
  });
  useLayoutEffect(() => {
    const focus = pendingFocus.current;
    if (!focus) return;
    pendingFocus.current = null;
    const moveButton =
      focus.control === RouteFocusControl.Target
        ? undefined
        : routeMoveRefs.current.get(`${focus.routeId}:${focus.control}`);
    (
      moveButton ??
      routeControlRefs.current.get(`${focus.routeId}:${AliasField.RouteTo}`)
    )?.focus();
  }, [routes]);
  const [localError, setLocalError] = useState<LocalValidationError | null>(
    null,
  );
  // A route error belongs to its control. Keep focus there, or on the summary
  // alert, and reveal the alert near that control.
  useLayoutEffect(() => {
    if (!localError) return;
    const target =
      localError.field === AliasField.Name
        ? nameInput.current
        : localError.routeId !== undefined && localError.field !== undefined
          ? routeControlRefs.current.get(
              `${localError.routeId}:${localError.field}`,
            )
          : errorAlert.current;
    target?.focus({ preventScroll: true });
    errorAlert.current?.scrollIntoView?.({ block: "nearest" });
  }, [localError]);
  // The name that the operator has seen the replacement warning for.
  const [warnedName, setWarnedName] = useState("");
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

  function controlRef(routeId: number, field: AliasField) {
    return (element: HTMLElement | null) => {
      const key = `${routeId}:${field}`;
      if (element) routeControlRefs.current.set(key, element);
      else routeControlRefs.current.delete(key);
    };
  }

  const { ranks, weightedCandidates } = attemptRanks(routes);

  const confirmsReplacement = warnedName !== "" && warnedName === name.trim();

  function updateRoute(index: number, patch: Partial<RouteDraft>) {
    if (pending) return;
    setRoutes((current) =>
      current.map((item, i) => (i === index ? { ...item, ...patch } : item)),
    );
  }

  function retarget(index: number, route: RouteDraft, Target: RouteTarget) {
    if (pending) return;
    if (localOnly && Target === RouteTarget.Pool) return;
    updateRoute(index, {
      Target,
      ...(route.contextDefault && { Context: defaultContext[Target] }),
    });
  }

  function moveRoute(index: number, delta: number) {
    if (pending) return;
    const target = index + delta;
    if (target < 0 || target >= routes.length) return;
    pendingFocus.current = {
      routeId: routes[index].id,
      control: delta < 0 ? RouteFocusControl.Up : RouteFocusControl.Down,
    };
    setRoutes((current) => {
      const next = [...current];
      [next[index], next[target]] = [next[target], next[index]];
      return next;
    });
  }

  function removeRoute(index: number) {
    if (pending) return;
    const adjacentRoute = routes[index + 1] ?? routes[index - 1];
    if (!adjacentRoute) return;
    pendingFocus.current = {
      routeId: adjacentRoute.id,
      control: RouteFocusControl.Target,
    };
    setRoutes((current) => current.filter((_, i) => i !== index));
  }

  function addRoute() {
    if (pending) return;
    // The new route is inserted before the Add button, which moves it below
    // the scrollable dialog, so focus the new route's first control instead.
    const route = emptyRoute(nextRouteId.current++);
    pendingFocus.current = {
      routeId: route.id,
      control: RouteFocusControl.Target,
    };
    setRoutes((current) => [...current, route]);
  }

  function handleSubmit(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault();
    if (pending || blocked || aliasChanged) return;
    setLocalError(null);
    const trimmedName = name.trim();
    if (!trimmedName) {
      setLocalError({
        message: t("aliasForm.checkName"),
        field: AliasField.Name,
      });
      return;
    }
    const built: Values[] = [];
    for (let i = 0; i < routes.length; i++) {
      const r = routes[i];
      const pooled = r.Target === RouteTarget.Pool;
      if (localOnly && pooled) {
        setLocalError({
          message: t("aliasForm.localOnlyPoolRoute", { number: i + 1 }),
          routeId: r.id,
          field: AliasField.RouteTo,
        });
        return;
      }
      const target = r[r.Target].trim();
      if (!target || !r.Model.trim()) {
        setLocalError({
          message: t("dialog.routeIncomplete", {
            number: i + 1,
            target: t(pooled ? "dialog.routePool" : "dialog.routeProvider"),
          }),
          routeId: r.id,
          field: !target
            ? pooled
              ? AliasField.Pool
              : AliasField.Provider
            : AliasField.Model,
        });
        return;
      }
      const ctx = Number(r.Context.trim() || defaultContext[r.Target]);
      if (!Number.isSafeInteger(ctx) || ctx < 0) {
        setLocalError({
          message: t("aliasForm.routeNeedsAWholeNumber", { number: i + 1 }),
          routeId: r.id,
          field: AliasField.Context,
        });
        return;
      }
      const entry: Values = {
        ...r.hidden,
        [r.Target]: target,
        Model: r.Model.trim(),
        Context: ctx,
      };
      const priority = wholeNumber(r.Priority);
      const keyPriority = wholeNumber(r.KeyPriority);
      if (priority === undefined || (!pooled && keyPriority === undefined)) {
        setLocalError({
          message: t(
            priority === undefined
              ? "aliasForm.routePriorityNeedsAWholeNumber"
              : "aliasForm.routeKeyPriorityNeedsAWholeNumber",
            { number: i + 1 },
          ),
          routeId: r.id,
          field:
            priority === undefined
              ? AliasField.Priority
              : AliasField.KeyPriority,
        });
        return;
      }
      if (priority !== null) entry.Priority = priority;
      if (pooled) for (const field of providerFields) delete entry[field];
      else {
        if (r.Key.trim()) entry.Key = r.Key.trim();
        if (keyPriority !== null) entry.KeyPriority = keyPriority;
      }
      if (r.Features === r.storedFeatures.text && r.storedFeatures.explicit) {
        entry.Features = r.storedFeatures.list;
      } else if (r.Features.trim()) {
        const parts = r.Features.split(",").map((s) => s.trim());
        if (parts.includes("")) {
          setLocalError({
            message: t("aliasForm.removeEmptyEntriesInRoute", {
              number: i + 1,
            }),
            routeId: r.id,
            field: AliasField.Features,
          });
          return;
        }
        entry.Features = parts;
      }
      if (r.Free) {
        entry.Free = true;
        for (const rate of hiddenRates) {
          if (nonzeroPrice(entry[rate])) delete entry[rate];
        }
      } else {
        if (r.InputUSD.trim()) entry.InputUSD = r.InputUSD.trim();
        if (r.OutputUSD.trim()) entry.OutputUSD = r.OutputUSD.trim();
      }
      built.push(entry);
    }
    const orphaned = asArray(stored.Rules).find(
      (rule) => !built.some((entry) => entry.Model === rule.Model),
    );
    if (orphaned) {
      setLocalError({
        message: t("aliasForm.routingRulePrefersModelKeep", {
          name: String(orphaned.Name),
          model: String(orphaned.Model),
        }),
      });
      return;
    }
    // alias.set replaces the alias with the submitted name. Another alias with
    // this name keeps none of its routes or settings, so the operator confirms.
    const replaces =
      trimmedName !== initial?.Name && existingNames?.includes(trimmedName);
    if (replaces && warnedName !== trimmedName) {
      setWarnedName(trimmedName);
      return;
    }
    submittedRouteIds.current = routes.map((route) => route.id);
    onSubmitParams({ ...stored, Name: trimmedName, Routes: built });
  }

  const errorNotice = localError ? (
    <p
      ref={errorAlert}
      id={errorId}
      className="notice"
      role="alert"
      tabIndex={-1}
    >
      {localError.message}
    </p>
  ) : null;
  const invalidName = localError?.field === AliasField.Name;

  return (
    <form autoComplete="off" onSubmit={handleSubmit}>
      <label>
        <span>{t("aliasForm.aliasName")}</span>
        <input
          ref={nameInput}
          name="Name"
          required
          spellCheck={false}
          placeholder="coding-primary"
          value={name}
          readOnly={pending}
          aria-invalid={invalidName || undefined}
          aria-describedby={invalidName ? errorId : undefined}
          onChange={(e) => {
            if (pending) return;
            setName(e.target.value);
            // A name change withdraws the warning, also when the name returns
            // to the warned one later.
            setWarnedName("");
          }}
        />
      </label>
      {invalidName && errorNotice}
      {localOnly && (
        <p className="dialog-help" id={localOnlyHelpId}>
          {t("aliasForm.localOnlyRestriction")}
        </p>
      )}
      {localError && !localError.field && errorNotice}
      <div className="route-builder-list">
        {routes.map((route, index) => {
          const rank = ranks.get(route.id) ?? index;
          const weightedCandidate = weightedCandidates.get(route.id);
          const routeError =
            localError?.routeId === route.id ? localError.field : undefined;
          const ariaInvalid = (field: AliasField) =>
            routeError === field || undefined;
          const describedBy = (field: AliasField, extra?: string) =>
            [routeError === field ? errorId : undefined, extra]
              .filter(Boolean)
              .join(" ") || undefined;
          return (
            <fieldset
              className="route-builder-card"
              key={route.id}
              aria-label={
                weightedCandidate
                  ? t("aliasForm.weightedCandidate", weightedCandidate)
                  : rank === 0
                    ? t("common.n1Primary")
                    : t("aliasForm.fallback", { number: rank + 1 })
              }
            >
              <div className="route-builder-head">
                <div className="row">
                  <Badge
                    tone={
                      weightedCandidate === undefined && rank === 0
                        ? BadgeTone.Accent
                        : BadgeTone.Neutral
                    }
                  >
                    {weightedCandidate !== undefined
                      ? t("aliases.weight", {
                          weight: weightedCandidate.weight,
                        })
                      : rank === 0
                        ? t("common.n1Primary")
                        : t("aliasForm.fallback", { number: rank + 1 })}
                  </Badge>
                </div>
                <div className="row">
                  {index > 0 && (
                    <button
                      ref={(element) => {
                        const key = `${route.id}:${RouteFocusControl.Up}`;
                        if (element) routeMoveRefs.current.set(key, element);
                        else routeMoveRefs.current.delete(key);
                      }}
                      type="button"
                      className="ghost small"
                      disabled={pending}
                      onClick={() => moveRoute(index, -1)}
                    >
                      {t("common.moveUp")}
                    </button>
                  )}
                  {index < routes.length - 1 && (
                    <button
                      ref={(element) => {
                        const key = `${route.id}:${RouteFocusControl.Down}`;
                        if (element) routeMoveRefs.current.set(key, element);
                        else routeMoveRefs.current.delete(key);
                      }}
                      type="button"
                      className="ghost small"
                      disabled={pending}
                      onClick={() => moveRoute(index, 1)}
                    >
                      {t("common.moveDown")}
                    </button>
                  )}
                  {routes.length > 1 && (
                    <button
                      type="button"
                      className="danger-subtle small"
                      disabled={pending}
                      onClick={() => removeRoute(index)}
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
                    ref={controlRef(route.id, AliasField.RouteTo)}
                    disabled={pending}
                    aria-invalid={ariaInvalid(AliasField.RouteTo)}
                    aria-describedby={describedBy(
                      AliasField.RouteTo,
                      localOnly ? localOnlyHelpId : undefined,
                    )}
                    value={route.Target}
                    onChange={(e) =>
                      retarget(index, route, e.target.value as RouteTarget)
                    }
                  >
                    <option value={RouteTarget.Provider}>
                      {t("common.provider")}
                    </option>
                    <option value={RouteTarget.Pool} disabled={localOnly}>
                      {t("aliasForm.accountPool")}
                    </option>
                  </select>
                </label>
                {routeError === AliasField.RouteTo && errorNotice}
                {route.Target === RouteTarget.Pool ? (
                  <>
                    <label>
                      <span>{t("aliasForm.poolName")}</span>
                      <input
                        ref={controlRef(route.id, AliasField.Pool)}
                        required
                        spellCheck={false}
                        placeholder="coding-pool"
                        value={route.Pool}
                        readOnly={pending}
                        aria-invalid={ariaInvalid(AliasField.Pool)}
                        aria-describedby={describedBy(AliasField.Pool)}
                        onChange={(e) =>
                          updateRoute(index, { Pool: e.target.value })
                        }
                      />
                    </label>
                    {routeError === AliasField.Pool && errorNotice}
                  </>
                ) : (
                  <>
                    <label>
                      <span>{t("aliasForm.providerName")}</span>
                      <input
                        ref={controlRef(route.id, AliasField.Provider)}
                        required
                        spellCheck={false}
                        placeholder="openai"
                        value={route.Provider}
                        readOnly={pending}
                        aria-invalid={ariaInvalid(AliasField.Provider)}
                        aria-describedby={describedBy(AliasField.Provider)}
                        onChange={(e) =>
                          updateRoute(index, { Provider: e.target.value })
                        }
                      />
                    </label>
                    {routeError === AliasField.Provider && errorNotice}
                  </>
                )}
                <label>
                  <span>{t("aliasForm.upstreamModel")}</span>
                  <input
                    ref={controlRef(route.id, AliasField.Model)}
                    required
                    spellCheck={false}
                    placeholder="gpt-5"
                    value={route.Model}
                    readOnly={pending}
                    aria-invalid={ariaInvalid(AliasField.Model)}
                    aria-describedby={describedBy(AliasField.Model)}
                    onChange={(e) =>
                      updateRoute(index, { Model: e.target.value })
                    }
                  />
                </label>
                {routeError === AliasField.Model && errorNotice}
                {route.Target === RouteTarget.Provider && (
                  <label>
                    <span>{t("aliasForm.providerKeyNameOptional")}</span>
                    <input
                      spellCheck={false}
                      placeholder="prod-openai"
                      value={route.Key}
                      readOnly={pending}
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
                    ref={controlRef(route.id, AliasField.Context)}
                    type="number"
                    min={0}
                    required
                    value={route.Context}
                    readOnly={pending}
                    aria-invalid={ariaInvalid(AliasField.Context)}
                    aria-describedby={describedBy(AliasField.Context)}
                    onChange={(e) =>
                      updateRoute(index, {
                        Context: e.target.value,
                        contextDefault:
                          e.target.value === defaultContext[route.Target],
                      })
                    }
                  />
                </label>
                {routeError === AliasField.Context && errorNotice}
                <label>
                  <span>{t("aliasForm.inputUsdPerTokenOptional")}</span>
                  <input
                    spellCheck={false}
                    placeholder="0.0000025"
                    disabled={route.Free}
                    readOnly={pending}
                    value={route.Free ? "" : route.InputUSD}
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
                    disabled={route.Free}
                    readOnly={pending}
                    value={route.Free ? "" : route.OutputUSD}
                    onChange={(e) =>
                      updateRoute(index, { OutputUSD: e.target.value })
                    }
                  />
                </label>
              </div>
              <div className="form-grid-2">
                <label>
                  <span>{t("aliasForm.priorityOptional")}</span>
                  <input
                    ref={controlRef(route.id, AliasField.Priority)}
                    inputMode="numeric"
                    spellCheck={false}
                    placeholder="0"
                    value={route.Priority}
                    readOnly={pending}
                    aria-invalid={ariaInvalid(AliasField.Priority)}
                    aria-describedby={describedBy(AliasField.Priority)}
                    onChange={(e) =>
                      updateRoute(index, { Priority: e.target.value })
                    }
                  />
                </label>
                {routeError === AliasField.Priority && errorNotice}
                {route.Target === RouteTarget.Provider && (
                  <>
                    <label>
                      <span>{t("aliasForm.keyPriorityOptional")}</span>
                      <input
                        ref={controlRef(route.id, AliasField.KeyPriority)}
                        inputMode="numeric"
                        spellCheck={false}
                        placeholder="0"
                        value={route.KeyPriority}
                        readOnly={pending}
                        aria-invalid={ariaInvalid(AliasField.KeyPriority)}
                        aria-describedby={describedBy(AliasField.KeyPriority)}
                        onChange={(e) =>
                          updateRoute(index, { KeyPriority: e.target.value })
                        }
                      />
                    </label>
                    {routeError === AliasField.KeyPriority && errorNotice}
                  </>
                )}
              </div>
              <div className="form-grid-2">
                <label>
                  <span>{t("aliasForm.featuresCommaSeparatedOptional")}</span>
                  <input
                    ref={controlRef(route.id, AliasField.Features)}
                    spellCheck={false}
                    placeholder="tools, vision"
                    value={route.Features}
                    readOnly={pending}
                    aria-invalid={ariaInvalid(AliasField.Features)}
                    aria-describedby={describedBy(AliasField.Features)}
                    onChange={(e) =>
                      updateRoute(index, { Features: e.target.value })
                    }
                  />
                </label>
                {routeError === AliasField.Features && errorNotice}
                <label className="field-check">
                  <span>{t("aliasForm.thisModelIsFreeOptional")}</span>
                  <input
                    type="checkbox"
                    checked={route.Free}
                    disabled={pending}
                    onChange={(e) =>
                      updateRoute(index, { Free: e.target.checked })
                    }
                  />
                </label>
              </div>
            </fieldset>
          );
        })}
      </div>
      <div>
        <button
          type="button"
          className="secondary small"
          disabled={pending}
          onClick={addRoute}
        >
          {t("aliasForm.addFallbackRoute")}
        </button>
      </div>
      {aliasChanged && (
        <p className="notice" role="alert">
          {t("aliasForm.aliasChangedWhileEditing")}
        </p>
      )}
      {confirmsReplacement && (
        <p className="notice" role="alert">
          {t("aliasForm.replacesExistingAlias", { name: name.trim() })}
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
        <button
          className="primary"
          disabled={pending || blocked || aliasChanged}
        >
          {confirmsReplacement
            ? t("aliasForm.replaceAlias")
            : t("common.bindAlias")}
        </button>
      </div>
    </form>
  );
}
