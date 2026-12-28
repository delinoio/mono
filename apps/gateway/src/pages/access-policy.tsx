// SPDX-License-Identifier: Apache-2.0
import { useEffect, useRef, useState } from "react";
import {
  asArray,
  asRecord,
  BadgeTone,
  formatCompactTokens,
  formatDateShort,
  formatDateTime,
  formatMicroUSD,
  formatNumber,
  formatRelativeTime,
  isZeroTime,
  redactValue,
} from "../format";
import { plural, t } from "../i18n";
import {
  canOperate,
  execute,
  friendly,
  maskGuardPatterns,
  pageDefinition,
  type Values,
} from "../operations";
import {
  Badge,
  EmptyState,
  FilterPills,
  KpiCard,
  RawJsonDetails,
  SearchInput,
} from "../ui";
import {
  useVirtualKeyClock,
  virtualKeysById,
  virtualKeyStatus,
  VirtualKeyStatus,
} from "../virtual-key-lifecycle";
import type { PageContext } from "./types";

/* ==========================================================================
   Virtual Keys Page (Redesigned)
   ========================================================================== */

// `Rotation.Status` values of a rotation that is not finished. They mirror
// `Scheduled` and `Delivering` in oss-servers/gateway/keys/rotation.go, which the server
// treats as the one active plan of a key.
enum PendingRotationStatus {
  Scheduled = "scheduled",
  Delivering = "unconfirmed",
}

function isRotationPending(rotation: Values): boolean {
  return Object.values<unknown>(PendingRotationStatus).includes(
    rotation.Status,
  );
}

export function VirtualKeysPage({ permissions, data, open }: PageContext) {
  const [filter, setFilter] = useState("");
  const [statusFilter, setStatusFilter] = useState<
    "all" | "active" | "ephemeral" | "revoked"
  >("all");
  const rows = asArray<Values>(data);
  const canIssue = canOperate("key.issue", permissions);
  const now = useVirtualKeyClock(rows);
  const byId = virtualKeysById(rows);
  const statuses = new Map(
    rows.map((row) => [row, virtualKeyStatus(row, byId, now)]),
  );
  const activeRows = rows.filter(
    (r) => statuses.get(r) === VirtualKeyStatus.Active,
  );
  const primaryActive = activeRows.filter((r) => !r.ParentID).length;
  const ephemeralActive = activeRows.filter((r) => Boolean(r.ParentID)).length;
  const revokedCount = rows.filter(
    (r) => statuses.get(r) === VirtualKeyStatus.Revoked,
  ).length;
  const scheduledRotations = rows.filter((r) =>
    isRotationPending(asRecord(r.Rotation)),
  );
  const nextRotation = scheduledRotations
    .map((r) => asRecord(r.Rotation).At)
    .filter((v) => !isZeroTime(v))
    // key.list keeps the offset and fraction width that the client wrote, so
    // the text order of these RFC 3339 values is not their time order.
    .sort((a, b) => Date.parse(String(a)) - Date.parse(String(b)))[0];

  // Keep ephemeral child keys grouped right beneath their parent key.
  const ordered: Values[] = [];
  const childrenByParent = new Map<string, Values[]>();
  const roots: Values[] = [];
  for (const row of rows) {
    const parentId = String(row.ParentID ?? "");
    if (parentId && byId.has(parentId)) {
      const list = childrenByParent.get(parentId) ?? [];
      list.push(row);
      childrenByParent.set(parentId, list);
    } else {
      roots.push(row);
    }
  }
  for (const root of roots) {
    ordered.push(root);
    for (const child of childrenByParent.get(String(root.ID ?? "")) ?? []) {
      ordered.push(child);
    }
  }

  const query = filter.trim().toLowerCase();
  const matches = ordered.filter((row) => {
    const status = statuses.get(row);
    if (statusFilter === "active" && status !== VirtualKeyStatus.Active)
      return false;
    if (statusFilter === "ephemeral" && !row.ParentID) return false;
    if (statusFilter === "revoked" && status !== VirtualKeyStatus.Revoked)
      return false;
    if (!query) return true;
    return `${row.Name ?? ""} ${row.ID ?? ""} ${row.Owner ?? ""} ${row.ParentID ?? ""} ${row.RunID ?? ""}`
      .toLowerCase()
      .includes(query);
  });

  return (
    <>
      <div className="page-header">
        <div className="page-title-group">
          <h1 id="title" tabIndex={-1}>
            {t("keys.virtualKeys")}
          </h1>
          <p id="description">{t("keys.issueClientTokensEnforcePer")}</p>
        </div>
        {canIssue && (
          <div className="page-primary-action">
            <button
              type="button"
              className="primary"
              onClick={() => open({ action: "key.issue" })}
            >
              {t("keys.issueVirtualKey")}
            </button>
          </div>
        )}
      </div>

      <div className="kpi-grid">
        <KpiCard
          label={t("keys.activeKeys")}
          value={formatNumber(activeRows.length)}
          caption={t("keys.primaryEphemeral", {
            primaryActive,
            ephemeralActive,
          })}
        />
        <KpiCard
          label={t("keys.scheduledRotations")}
          value={formatNumber(scheduledRotations.length)}
          caption={
            nextRotation
              ? t("keys.next", { nextRotation: formatDateTime(nextRotation) })
              : t("keys.noneScheduled")
          }
        />
        <KpiCard
          label={t("keys.revokedKeys")}
          value={formatNumber(revokedCount)}
          caption={t("keys.retainedForAudit")}
        />
      </div>

      {rows.length === 0 ? (
        <EmptyState
          title={t("common.noRecordsYet")}
          description={
            canIssue
              ? t("keys.selectIssueVirtualKeyAbove")
              : t("keys.refreshAfterAWorkspaceAdministrator")
          }
        />
      ) : (
        <article className="table-card">
          <div className="table-toolbar">
            <div className="row grow">
              <SearchInput
                id="filter-virtual-keys"
                label={t("keys.filterVirtualKeys")}
                placeholder={t("keys.filterVirtualKeysPlaceholder")}
                value={filter}
                onChange={setFilter}
              />
              <FilterPills
                label={t("keys.keyStatusFilter")}
                value={statusFilter}
                onChange={setStatusFilter}
                options={[
                  { value: "all", label: t("common.all") },
                  { value: "active", label: t("common.active") },
                  { value: "ephemeral", label: t("keys.ephemeral") },
                  { value: "revoked", label: t("common.revoked") },
                ]}
              />
            </div>
            <Badge>{plural("keys.keysCount", matches.length)}</Badge>
          </div>

          <div
            className="scroll"
            tabIndex={0}
            role="region"
            aria-label={t("keys.virtualKeysTable")}
          >
            <table>
              <thead>
                <tr>
                  <th>{t("common.key")}</th>
                  <th>{t("common.status")}</th>
                  <th>{t("keys.grants")}</th>
                  <th>{t("keys.limits")}</th>
                  <th>{t("keys.rotationExpiry")}</th>
                  <th className="cell-actions">{t("common.actions")}</th>
                </tr>
              </thead>
              <tbody>
                {matches.map((row) => {
                  const id = String(row.ID ?? "");
                  const name = String(row.Name || id);
                  const status = statuses.get(row);
                  const active = status === VirtualKeyStatus.Active;
                  const revoked = status === VirtualKeyStatus.Revoked;
                  const expired = status === VirtualKeyStatus.Expired;
                  const ephemeral = Boolean(row.ParentID);
                  const models = asArray<string>(row.Models);
                  const providers = asArray<string>(row.Providers);
                  const grants = [...models, ...providers];
                  // An omitted (null) list inherits the enclosing scope, but
                  // an explicit empty list grants nothing.
                  const grantsNothing = [row.Models, row.Providers].some(
                    (list) => Array.isArray(list) && list.length === 0,
                  );
                  const rotation = asRecord(row.Rotation);
                  const hasScheduledRotation = isRotationPending(rotation);
                  const parentRow = row.ParentID
                    ? byId.get(String(row.ParentID))
                    : undefined;

                  const limitParts = [
                    typeof row.MicroUSD === "number" && row.MicroUSD > 0
                      ? t("keys.cap", {
                          microUSD: formatMicroUSD(row.MicroUSD),
                        })
                      : null,
                    typeof row.Requests === "number" && row.Requests > 0
                      ? t("keys.req", {
                          requests: formatCompactTokens(row.Requests),
                        })
                      : null,
                    typeof row.Tokens === "number" && row.Tokens > 0
                      ? t("keys.tok", {
                          tokens: formatCompactTokens(row.Tokens),
                        })
                      : null,
                  ].filter(Boolean);

                  return (
                    <tr key={id}>
                      <td>
                        <div
                          className={
                            ephemeral ? "cell-stack cell-indent" : "cell-stack"
                          }
                        >
                          <div className="row">
                            <span className="cell-strong">
                              {ephemeral ? `↳ ${name}` : name}
                            </span>
                            {ephemeral && (
                              <Badge tone={BadgeTone.Accent}>
                                {t("keys.ephemeral")}
                              </Badge>
                            )}
                          </div>
                          <span className="caption cell-mono">
                            {ephemeral
                              ? [
                                  t("keys.parent", {
                                    name: String(
                                      parentRow?.Name || row.ParentID,
                                    ),
                                  }),
                                  row.RunID
                                    ? t("keys.run", {
                                        runID: String(row.RunID),
                                      })
                                    : null,
                                ]
                                  .filter(Boolean)
                                  .join(" · ")
                              : [
                                  id,
                                  row.Owner
                                    ? t("keys.owner", {
                                        owner: String(row.Owner),
                                      })
                                    : null,
                                ]
                                  .filter(Boolean)
                                  .join(" · ")}
                          </span>
                        </div>
                      </td>
                      <td>
                        <Badge
                          tone={
                            revoked
                              ? BadgeTone.Danger
                              : active
                                ? BadgeTone.Success
                                : BadgeTone.Warning
                          }
                        >
                          {revoked
                            ? t("common.revoked")
                            : expired
                              ? t("keys.expired")
                              : active
                                ? t("common.active")
                                : t("keys.parentUnavailable")}
                        </Badge>
                      </td>
                      <td>
                        {revoked ? (
                          <span className="caption">—</span>
                        ) : grantsNothing ? (
                          <Badge tone={BadgeTone.Warning}>
                            {t("keys.grantsNothing")}
                          </Badge>
                        ) : grants.length === 0 ? (
                          <Badge>{t("keys.allAliases")}</Badge>
                        ) : (
                          <div className="pill-list">
                            {grants.slice(0, 3).map((g) => (
                              <Badge key={g}>{g}</Badge>
                            ))}
                            {grants.length > 3 && (
                              <Badge>+{grants.length - 3}</Badge>
                            )}
                          </div>
                        )}
                      </td>
                      <td className="tabular">
                        {revoked || limitParts.length === 0 ? (
                          <span className="caption">
                            {revoked ? "—" : t("keys.workspaceDefaults")}
                          </span>
                        ) : (
                          limitParts.join(" · ")
                        )}
                      </td>
                      <td>
                        {!isZeroTime(row.RevokedAt) ? (
                          <span className="caption">
                            {t("keys.revoked", {
                              revokedAt: formatDateShort(row.RevokedAt),
                            })}
                          </span>
                        ) : !revoked && hasScheduledRotation ? (
                          <Badge tone={BadgeTone.Accent}>
                            {t("keys.scheduled", {
                              at: formatDateTime(rotation.At),
                            })}
                          </Badge>
                        ) : !isZeroTime(row.ExpiresAt) ? (
                          <span className="caption">
                            {t("keys.expires", {
                              expiresAt: formatRelativeTime(row.ExpiresAt),
                            })}
                          </span>
                        ) : (
                          <span className="caption">
                            {t("keys.noExpiration")}
                          </span>
                        )}
                      </td>
                      <td className="cell-actions">
                        <div className="row row-end">
                          {active &&
                            !ephemeral &&
                            canOperate("key.rotate", permissions) && (
                              <button
                                type="button"
                                className="link"
                                onClick={() =>
                                  open({
                                    action: "key.rotate",
                                    initial: { KeyID: id },
                                  })
                                }
                              >
                                {t("common.rotate")}
                              </button>
                            )}
                          {active &&
                            !ephemeral &&
                            canOperate("key.update", permissions) && (
                              <button
                                type="button"
                                className="link"
                                onClick={() =>
                                  open({
                                    action: "key.update",
                                    initial: { KeyID: id },
                                  })
                                }
                              >
                                {t("common.edit")}
                              </button>
                            )}
                          <button
                            type="button"
                            className="link"
                            aria-label={t("keys.inspect", { name })}
                            onClick={() => open({ row, page: "Virtual keys" })}
                          >
                            {t("common.inspect")}
                          </button>
                          {active && canOperate("key.revoke", permissions) && (
                            <button
                              type="button"
                              className="danger-subtle small"
                              onClick={() =>
                                open({
                                  action: "key.revoke",
                                  initial: { KeyID: id },
                                })
                              }
                            >
                              {t("common.revoke")}
                            </button>
                          )}
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </article>
      )}
    </>
  );
}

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
    if (selectedKey) void inspectKeyPolicy(selectedKey, true);
  }, [data]);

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
      if (typeof v === "number" && v > 0) {
        const existing = mergedLimits[k];
        if (typeof existing !== "number" || v < existing) {
          mergedLimits[k] = v;
        }
      }
    }
  }
  const directLimits = asRecord(direct.Limits);
  for (const [k, v] of Object.entries(directLimits)) {
    if (typeof v === "number" && v > 0 && mergedLimits[k] == null) {
      mergedLimits[k] = v;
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
  const priorities = Object.keys(asRecord(queue.Priorities));

  // The Gateway enforces each blocking calendar window of a layer next to the
  // lifetime Budget, so a workspace with only a daily cap is not unlimited.
  // A warning window blocks nothing. Show the smallest cap of each period.
  const windowCaps = new Map<string, number>();
  for (const layer of [...limitsList, topLimits, directLimits]) {
    for (const window of asArray<Values>(asRecord(layer).Windows)) {
      const { Period, Amount, Action } = asRecord(window);
      if (Action !== "block" || typeof Amount !== "number" || !(Amount >= 0))
        continue;
      const period = String(Period);
      const existing = windowCaps.get(period);
      if (existing === undefined || Amount < existing)
        windowCaps.set(period, Amount);
    }
  }
  const windowLabels: Record<string, string> = {
    daily: t("accounts.windowDaily"),
    weekly: t("accounts.windowWeekly"),
    monthly: t("accounts.windowMonthly"),
  };
  const budgetParts = [
    ...(typeof mergedLimits.Budget === "number" && mergedLimits.Budget > 0
      ? [formatMicroUSD(mergedLimits.Budget)]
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
    typeof mergedLimits.RPM === "number" && mergedLimits.RPM > 0
      ? formatNumber(mergedLimits.RPM)
      : t("common.unlimited");
  const concurrencyDisplay =
    typeof mergedLimits.Concurrency === "number" && mergedLimits.Concurrency > 0
      ? formatNumber(mergedLimits.Concurrency)
      : t("common.unlimited");
  const tokenCapDisplay =
    typeof mergedLimits.Tokens === "number" && mergedLimits.Tokens > 0
      ? plural("policies.tokens", mergedLimits.Tokens)
      : t("common.unlimited");
  const requestCapDisplay =
    typeof mergedLimits.Requests === "number" && mergedLimits.Requests > 0
      ? plural("policies.requests", mergedLimits.Requests)
      : t("common.unlimited");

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
              onClick={() => {
                setScopeMode("workspace");
                setError("");
              }}
            >
              {t("policies.workspaceDefault")}
            </button>
            <button
              type="button"
              className={
                scopeMode === "key" ? "seg-btn seg-btn-active" : "seg-btn"
              }
              aria-pressed={scopeMode === "key"}
              onClick={() => setScopeMode("key")}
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
                  <dt>{t("policies.maxQueueDepth")}</dt>
                  <dd className="tabular">
                    {typeof queue.Depth === "number" && queue.Depth > 0
                      ? plural("policies.requests", queue.Depth)
                      : t("policies.default")}
                  </dd>
                </div>
                <div className="kv-row">
                  <dt>{t("policies.queueDeadline")}</dt>
                  <dd className="tabular">
                    {typeof queue.MaxWaitSeconds === "number" &&
                    queue.MaxWaitSeconds > 0
                      ? t("policies.s", {
                          maxWaitSeconds: queue.MaxWaitSeconds,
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
                summary={plural(
                  "policies.rawJsonLayers",
                  Math.max(1, inherited.length),
                )}
              />
            </div>
          </article>
        </>
      )}
    </>
  );
}
