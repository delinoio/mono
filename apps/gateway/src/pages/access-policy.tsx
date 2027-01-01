// SPDX-License-Identifier: Apache-2.0
import { useEffect, useRef, useState } from "react";
import {
  asArray,
  asRecord,
  BadgeTone,
  formatMicroUSD,
  formatNumber,
  redactValue,
} from "../format";
import { plural, t } from "../i18n";
import { pageDefinition } from "../navigation";
import { policyLayerActive } from "../policy-layers";
import {
  canOperate,
  execute,
  friendly,
  maskGuardPatterns,
  type Values,
} from "../operations";
import { Badge, RawJsonDetails } from "../ui";
import type { PageContext } from "./types";

export { VirtualKeysPage } from "./virtual-keys";

/* ==========================================================================
   Policies Page (Completely Redesigned)
   ========================================================================== */

const guardToolLists = [
  { field: "AllowNames", label: "policies.allowNames", allowlist: true },
  { field: "DenyNames", label: "policies.denyNames", allowlist: false },
  { field: "AllowTypes", label: "policies.allowTypes", allowlist: true },
  { field: "DenyTypes", label: "policies.denyTypes", allowlist: false },
] as const;

// Calendar periods from the shortest to the longest. An unknown one comes last.
function windowOrder(period: string) {
  const index = ["daily", "weekly", "monthly"].indexOf(period);
  return index < 0 ? Number.MAX_SAFE_INTEGER : index;
}

/** A stored limit, including exact 64-bit BigInt values from policy.get. */
type Limit = number | bigint;

function limitAmount(value: unknown): Limit | undefined {
  if (typeof value === "bigint") return value >= 0n ? value : undefined;
  if (typeof value === "number" && Number.isFinite(value) && value >= 0)
    return value;
  return undefined;
}

const positiveLimit = (value: Limit) =>
  typeof value === "bigint" ? value > 0n : value > 0;

function limitBelow(a: Limit, b: Limit): boolean {
  if (typeof a === "number" && typeof b === "number") return a < b;
  if (
    (typeof a === "bigint" || Number.isInteger(a)) &&
    (typeof b === "bigint" || Number.isInteger(b))
  )
    return (
      (typeof a === "bigint" ? a : BigInt(a)) <
      (typeof b === "bigint" ? b : BigInt(b))
    );
  return Number(a) < Number(b);
}

function guardSettings(policy: Values) {
  const guard = asRecord(policy.Guard);
  const settings: { label: string; entries: string[] }[] = [];
  const rules = asArray<Values>(guard.Rules);
  if (rules.length > 0) {
    settings.push({
      label: t("policies.contentRules"),
      entries: rules.map((rule) => `${rule.ID} · ${rule.Action}`),
    });
  }
  for (const { field, label, allowlist } of guardToolLists) {
    const list = guard[field];
    // An empty allowlist denies all tools. An empty denylist has no effect.
    if (Array.isArray(list) && (allowlist || list.length > 0)) {
      settings.push({ label: t(label), entries: list as string[] });
    }
  }
  return settings;
}

// The gateway reads a missing list as no restriction and an empty list as a
// denial of everything, so the two must not look the same.
function AllowedList({
  list,
  unrestricted,
}: {
  list: unknown;
  unrestricted: string;
}) {
  if (!Array.isArray(list)) return <Badge>{unrestricted}</Badge>;
  if (list.length === 0) {
    return <Badge tone={BadgeTone.Warning}>{t("keys.grantsNothing")}</Badge>;
  }
  return (list as string[]).map((item) => <Badge key={item}>{item}</Badge>);
}

export function PoliciesPage({
  session,
  permissions,
  data,
  open,
}: PageContext) {
  const [scopeMode, setScopeMode] = useState<"workspace" | "key">("workspace");
  const [selectedKey, setSelectedKey] = useState("");
  const [keyList, setKeyList] = useState<{
    keys?: Values[];
    error?: string;
    loading: boolean;
  }>({ loading: true });
  const [keyListRetry, setKeyListRetry] = useState(0);
  const [keyPolicy, setKeyPolicy] = useState<Values | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const canManage = canOperate("policy.set", permissions);
  const canListKeys =
    Boolean(session.Workspace) &&
    permissions.includes("view") &&
    Boolean(pageDefinition("Virtual keys"));

  useEffect(() => {
    if (!canListKeys) {
      setKeyList({ loading: false });
      return;
    }
    const controller = new AbortController();
    const { signal } = controller;
    setKeyList(({ keys }) => ({ keys, loading: true }));
    execute(session, "key.list", {}, signal)
      .then((res) => {
        if (!signal.aborted)
          setKeyList({ keys: asArray<Values>(res.data), loading: false });
      })
      .catch((err: unknown) => {
        if (!signal.aborted)
          setKeyList(({ keys }) => ({
            keys,
            error: friendly(err),
            loading: false,
          }));
      });
    return () => controller.abort();
  }, [canListKeys, session, keyListRetry]);

  // Only the latest selection may set the panel, the error and the busy state.
  const policyRequest = useRef<AbortController | null>(null);

  async function inspectKeyPolicy(keyId: string, reload = false) {
    policyRequest.current?.abort();
    const controller = new AbortController();
    policyRequest.current = controller;
    setSelectedKey(keyId);
    // Never show the policy of one key under another one. A reload of the same
    // key keeps its last policy until the new reply replaces it.
    if (!reload) setKeyPolicy(null);
    setError("");
    setBusy(Boolean(keyId));
    if (!keyId) return;
    try {
      const res = await execute(
        session,
        "policy.get",
        { Key: keyId },
        controller.signal,
      );
      if (!controller.signal.aborted) setKeyPolicy(asRecord(res.data));
    } catch (err) {
      if (!controller.signal.aborted) {
        // After a failed reload, the last policy is no longer known to be
        // current, so show only the error.
        setKeyPolicy(null);
        setError(friendly(err));
      }
    } finally {
      if (!controller.signal.aborted) setBusy(false);
    }
  }

  // Refresh loads the workspace policy again, which delivers new `data`. The
  // policy of a selected key comes from its own request, so read it again as
  // well. Otherwise the key keeps showing limits that changed meanwhile.
  const shownData = useRef(data);
  useEffect(() => {
    if (shownData.current === data) return;
    shownData.current = data;
    if (scopeMode === "key" && selectedKey)
      void inspectKeyPolicy(selectedKey, true);
  }, [data]);

  // A successful key list refresh that no longer contains the selected key
  // drops that target. Clear the policy and the edit target with it so the
  // page shows the workspace policy instead of the removed key.
  useEffect(() => {
    if (keyList.loading || keyList.error) return;
    if (!selectedKey || !keyList.keys) return;
    if (keyList.keys.some((key) => String(key.ID) === selectedKey)) return;
    policyRequest.current?.abort();
    policyRequest.current = null;
    setSelectedKey("");
    setKeyPolicy(null);
    setBusy(false);
    setError("");
  }, [keyList, selectedKey]);

  // The workspace policy must not show a key read's loading badge or error.
  // Cancel the active read, and read the selected key again on return.
  function selectWorkspaceScope() {
    policyRequest.current?.abort();
    policyRequest.current = null;
    setScopeMode("workspace");
    setBusy(false);
    setError("");
  }

  function selectKeyScope() {
    if (scopeMode === "key") return;
    setScopeMode("key");
    if (selectedKey) void inspectKeyPolicy(selectedKey, true);
  }

  // A selected key has no policy to show until its own reply arrives, and
  // after a failure. The workspace policy must not stand in for it.
  const keyPending = scopeMode === "key" && selectedKey !== "" && !keyPolicy;
  const activePolicy = maskGuardPatterns(
    redactValue(scopeMode === "key" && keyPolicy ? keyPolicy : asRecord(data)),
  );
  const direct = asRecord(activePolicy.Direct);
  const effective = asRecord(activePolicy.Effective);
  const inherited = asArray<Values>(activePolicy.Inherited);
  const limitsList = asArray<Values>(activePolicy.Limits);
  const queue = asRecord(activePolicy.Queue);

  // Merge limits from Limits[] or Direct.Limits / top-level Limits (supports test fixtures too)
  const topLimits =
    activePolicy.Limits && !Array.isArray(activePolicy.Limits)
      ? asRecord(activePolicy.Limits)
      : {};
  const mergedLimits: Values = { ...topLimits };
  for (const item of limitsList) {
    for (const [k, v] of Object.entries(asRecord(item))) {
      const value = limitAmount(v);
      if (value === undefined || !positiveLimit(value)) continue;
      const existing = limitAmount(mergedLimits[k]);
      if (existing === undefined || limitBelow(value, existing)) {
        mergedLimits[k] = value;
      }
    }
  }
  const directLimits = asRecord(direct.Limits);
  for (const [k, v] of Object.entries(directLimits)) {
    const value = limitAmount(v);
    if (
      value !== undefined &&
      positiveLimit(value) &&
      mergedLimits[k] == null
    ) {
      mergedLimits[k] = value;
    }
  }

  // The Gateway enforces each layer's guard, so show them apart: allowlists of
  // different layers intersect and cannot be merged into one list.
  const guardLayers = [
    ...inherited.map((policy, index) => ({
      label:
        index === 0
          ? t("policies.workspacePolicy")
          : policy.Key
            ? t("policies.parentKeyPolicy", { key: String(policy.Key) })
            : t("policies.parentKeyPolicyValue"),
      settings: guardSettings(policy),
    })),
    { label: t("policies.virtualKeyPolicy"), settings: guardSettings(direct) },
  ].filter((layer) => layer.settings.length > 0);
  const activeLayerCount = Math.max(
    1,
    inherited.filter(policyLayerActive).length +
      (policyLayerActive(direct) ? 1 : 0),
  );
  const priorities = Object.keys(asRecord(queue.Priorities));
  const queueEnabled = queue.Enabled === true;

  // The Gateway enforces each blocking calendar window of a layer next to the
  // lifetime Budget, so a workspace with only a daily cap is not unlimited.
  // A warning window blocks nothing. Show the smallest cap of each period.
  const windowCaps = new Map<string, Limit>();
  for (const layer of [...limitsList, topLimits, directLimits]) {
    for (const window of asArray<Values>(asRecord(layer).Windows)) {
      const { Period, Amount, Action } = asRecord(window);
      const amount = limitAmount(Amount);
      if (Action !== "block" || amount === undefined) continue;
      const period = String(Period);
      const existing = windowCaps.get(period);
      if (existing === undefined || limitBelow(amount, existing))
        windowCaps.set(period, amount);
    }
  }
  const windowLabels: Record<string, string> = {
    daily: t("accounts.windowDaily"),
    weekly: t("accounts.windowWeekly"),
    monthly: t("accounts.windowMonthly"),
  };
  const budget = limitAmount(mergedLimits.Budget);
  const rpm = limitAmount(mergedLimits.RPM);
  const tpm = limitAmount(mergedLimits.TPM);
  const concurrency = limitAmount(mergedLimits.Concurrency);
  const tokens = limitAmount(mergedLimits.Tokens);
  const requests = limitAmount(mergedLimits.Requests);
  const budgetParts = [
    ...(budget !== undefined && positiveLimit(budget)
      ? [formatMicroUSD(budget)]
      : []),
    ...[...windowCaps]
      .sort(([a], [b]) => windowOrder(a) - windowOrder(b))
      .map(
        ([period, amount]) =>
          `${formatMicroUSD(amount)} ${windowLabels[period] ?? period}`,
      ),
  ];
  const budgetDisplay =
    budgetParts.length > 0 ? budgetParts.join(" · ") : t("common.unlimited");
  const rpmDisplay =
    rpm !== undefined && positiveLimit(rpm)
      ? formatNumber(rpm)
      : t("common.unlimited");
  const tpmDisplay =
    tpm !== undefined && positiveLimit(tpm)
      ? plural("policies.tokens", tpm)
      : t("common.unlimited");
  const concurrencyDisplay =
    concurrency !== undefined && positiveLimit(concurrency)
      ? formatNumber(concurrency)
      : t("common.unlimited");
  const tokenCapDisplay =
    tokens !== undefined && positiveLimit(tokens)
      ? plural("policies.tokens", tokens)
      : t("common.unlimited");
  const requestCapDisplay =
    requests !== undefined && positiveLimit(requests)
      ? plural("policies.requests", requests)
      : t("common.unlimited");
  const queueDepth = limitAmount(queue.Depth);
  const queueWait = limitAmount(queue.MaxWaitSeconds);

  return (
    <>
      <div className="page-header">
        <div className="page-title-group">
          <h1 id="title" tabIndex={-1}>
            {t("policies.policies")}
          </h1>
          <p id="description">
            {t("policies.inspectEffectiveWorkspaceOrVirtual")}
          </p>
        </div>
        {canManage && (
          <div className="page-primary-action">
            {canOperate("cache.invalidate", permissions) && (
              <button
                type="button"
                className="danger-subtle"
                onClick={() => open({ action: "cache.invalidate" })}
              >
                {t("policies.clearCache")}
              </button>
            )}
            <button
              type="button"
              className="primary"
              onClick={() =>
                open({
                  action: "policy.set",
                  initial:
                    scopeMode === "key" && selectedKey
                      ? { "Key?": selectedKey }
                      : undefined,
                })
              }
            >
              {t("common.replacePolicy")}
            </button>
          </div>
        )}
      </div>

      <article className="scope-bar">
        <div className="row">
          <div
            className="segmented-inline"
            role="group"
            aria-label={t("policies.policyScope")}
          >
            <button
              type="button"
              className={
                scopeMode === "workspace" ? "seg-btn seg-btn-active" : "seg-btn"
              }
              aria-pressed={scopeMode === "workspace"}
              onClick={selectWorkspaceScope}
            >
              {t("policies.workspaceDefault")}
            </button>
            <button
              type="button"
              className={
                scopeMode === "key" ? "seg-btn seg-btn-active" : "seg-btn"
              }
              aria-pressed={scopeMode === "key"}
              onClick={selectKeyScope}
            >
              {t("policies.virtualKeyEffective")}
            </button>
          </div>
          {scopeMode === "key" && (
            <select
              aria-label={t("policies.selectVirtualKeyToInspect")}
              aria-describedby={
                canListKeys && keyList.error
                  ? "policy-key-list-error"
                  : undefined
              }
              className="toolbar-select"
              value={selectedKey}
              onChange={(e) => void inspectKeyPolicy(e.target.value)}
            >
              <option value="">{t("policies.chooseAVirtualKey")}</option>
              {canListKeys &&
                keyList.keys?.map((k) => (
                  <option key={String(k.ID)} value={String(k.ID)}>
                    {String(k.Name || k.ID)} ({String(k.ID)})
                  </option>
                ))}
            </select>
          )}
        </div>
        <div className="row">
          {busy ? (
            <Badge tone={BadgeTone.Accent}>{t("policies.loadingPolicy")}</Badge>
          ) : (
            !keyPending && (
              <Badge tone={BadgeTone.Success} dot>
                {t("policies.effectivePolicyActive")}
              </Badge>
            )
          )}
          <button
            type="button"
            className="ghost small"
            onClick={() => open({ action: "policy.get" })}
          >
            {t("policies.lookupById")}
          </button>
        </div>
      </article>

      {canListKeys && keyList.loading && (
        <p className="caption" role="status">
          {t("policies.loadingKeyList")}
        </p>
      )}
      {canListKeys && keyList.error && (
        <div className="notice row">
          <span id="policy-key-list-error" role="alert">
            {t("policies.keyListLoadFailed", { reason: keyList.error })}
            {Boolean(keyList.keys?.length) && ` ${t("policies.keyListStale")}`}
          </span>
          <button
            type="button"
            className="ghost small"
            onClick={() => setKeyListRetry((attempt) => attempt + 1)}
          >
            {t("policies.retryKeyList")}
          </button>
        </div>
      )}

      {error && (
        <p className="notice" role="alert">
          {error}
        </p>
      )}

      {!keyPending && (
        <>
          <div className="policy-grid">
            <article className="surface-card">
              <h2>{t("policies.effectiveLimits")}</h2>
              <div className="stat-tile-grid">
                <div className="stat-tile">
                  <span className="stat-tile-label">
                    {t("policies.budget")}
                  </span>
                  <strong className="stat-tile-value">{budgetDisplay}</strong>
                </div>
                <div className="stat-tile">
                  <span className="stat-tile-label">
                    {t("common.requestsMinRpm")}
                  </span>
                  <strong className="stat-tile-value">{rpmDisplay}</strong>
                </div>
                <div className="stat-tile">
                  <span className="stat-tile-label">
                    {t("common.tokensMinTpm")}
                  </span>
                  <strong className="stat-tile-value">{tpmDisplay}</strong>
                </div>
                <div className="stat-tile">
                  <span className="stat-tile-label">
                    {t("policies.concurrencyLimit")}
                  </span>
                  <strong className="stat-tile-value">
                    {concurrencyDisplay}
                  </strong>
                </div>
                <div className="stat-tile">
                  <span className="stat-tile-label">{t("field.tokenCap")}</span>
                  <strong className="stat-tile-value">{tokenCapDisplay}</strong>
                </div>
                <div className="stat-tile">
                  <span className="stat-tile-label">
                    {t("field.requestCap")}
                  </span>
                  <strong className="stat-tile-value">
                    {requestCapDisplay}
                  </strong>
                </div>
              </div>
            </article>

            <article className="surface-card">
              <h2>{t("policies.accessAndRoutingRules")}</h2>
              <dl className="kv-compact">
                <div className="kv-row">
                  <dt>{t("policies.allowedModels")}</dt>
                  <dd className="pill-list">
                    <AllowedList
                      list={effective.Models}
                      unrestricted={t("policies.allWorkspaceAliases")}
                    />
                  </dd>
                </div>
                <div className="kv-row">
                  <dt>{t("policies.allowedProviders")}</dt>
                  <dd className="pill-list">
                    <AllowedList
                      list={effective.Providers}
                      unrestricted={t("policies.allConfiguredProviders")}
                    />
                  </dd>
                </div>
                <div className="kv-row">
                  <dt>{t("policies.localOnlyEnforcement")}</dt>
                  <dd>
                    <Badge
                      tone={
                        effective.LocalOnly
                          ? BadgeTone.Success
                          : BadgeTone.Neutral
                      }
                    >
                      {effective.LocalOnly
                        ? t("policies.enabled")
                        : t("common.disabled")}
                    </Badge>
                  </dd>
                </div>
              </dl>
            </article>

            <article className="surface-card">
              <h2>{t("policies.contentAndToolGuardrails")}</h2>
              {guardLayers.length === 0 ? (
                <p className="caption mt-sm">
                  {t("policies.noCustomContentOrTool")}
                </p>
              ) : (
                guardLayers.map((layer, layerIndex) => (
                  <section className="mt-md" key={layerIndex}>
                    <h3>{layer.label}</h3>
                    <dl className="kv-compact">
                      {layer.settings.map((setting) => (
                        <div className="kv-row" key={setting.label}>
                          <dt>{setting.label}</dt>
                          <dd className="pill-list">
                            {setting.entries.length === 0 ? (
                              <Badge tone={BadgeTone.Warning}>
                                {t("policies.noneAllToolCallsAre")}
                              </Badge>
                            ) : (
                              setting.entries.map((entry, entryIndex) => (
                                <Badge key={entryIndex} mono>
                                  {entry}
                                </Badge>
                              ))
                            )}
                          </dd>
                        </div>
                      ))}
                    </dl>
                  </section>
                ))
              )}
            </article>

            <article className="surface-card">
              <h2>{t("policies.queueAndPriority")}</h2>
              <dl className="kv-compact">
                <div className="kv-row">
                  <dt>{t("policies.priorityClasses")}</dt>
                  <dd className="pill-list">
                    {priorities.length > 0 ? (
                      priorities.map((p, i) => (
                        <Badge
                          key={p}
                          tone={i === 0 ? BadgeTone.Accent : BadgeTone.Neutral}
                        >
                          {p}
                        </Badge>
                      ))
                    ) : (
                      <Badge>{t("policies.default")}</Badge>
                    )}
                  </dd>
                </div>
                <div className="kv-row">
                  <dt>{t("policies.requestQueueing")}</dt>
                  <dd>
                    <Badge
                      tone={
                        queueEnabled ? BadgeTone.Success : BadgeTone.Neutral
                      }
                    >
                      {queueEnabled
                        ? t("policies.enabled")
                        : t("common.disabled")}
                    </Badge>
                  </dd>
                </div>
                <div className="kv-row">
                  <dt>{t("policies.maxQueueDepth")}</dt>
                  <dd className="tabular">
                    {queueDepth !== undefined && positiveLimit(queueDepth)
                      ? plural("policies.requests", queueDepth)
                      : t("policies.default")}
                  </dd>
                </div>
                <div className="kv-row">
                  <dt>{t("policies.queueDeadline")}</dt>
                  <dd className="tabular">
                    {queueWait !== undefined && positiveLimit(queueWait)
                      ? t("policies.s", {
                          maxWaitSeconds:
                            typeof queueWait === "number"
                              ? queueWait
                              : formatNumber(queueWait),
                        })
                      : t("policies.default")}
                  </dd>
                </div>
              </dl>
            </article>
          </div>

          <article className="surface-card">
            <div className="card-header-compact">
              <RawJsonDetails
                value={activePolicy}
                summary={plural("policies.rawJsonLayers", activeLayerCount)}
              />
            </div>
          </article>
        </>
      )}
    </>
  );
}
