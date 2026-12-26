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
import {
  canOperate,
  execute,
  friendly,
  pageDefinition,
  secretMask,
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
import type { PageContext } from "./types";

/* ==========================================================================
   Virtual Keys Page (Redesigned)
   ========================================================================== */

// `Rotation.Status` values of a rotation that is not finished. They mirror
// `Scheduled` and `Delivering` in oss/gateway/keys/rotation.go, which the server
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
  const now = Date.now();

  function classify(row: Values) {
    const revoked = !isZeroTime(row.RevokedAt);
    const expired =
      !isZeroTime(row.ExpiresAt) &&
      new Date(String(row.ExpiresAt)).getTime() <= now;
    const ephemeral = Boolean(row.ParentID);
    const active = !revoked && !expired;
    return { revoked, expired, ephemeral, active };
  }

  const activeRows = rows.filter((r) => classify(r).active);
  const primaryActive = activeRows.filter((r) => !r.ParentID).length;
  const ephemeralActive = activeRows.filter((r) => Boolean(r.ParentID)).length;
  const revokedCount = rows.filter((r) => classify(r).revoked).length;
  const scheduledRotations = rows.filter((r) =>
    isRotationPending(asRecord(r.Rotation)),
  );
  const nextRotation = scheduledRotations
    .map((r) => asRecord(r.Rotation).At)
    .filter((v) => !isZeroTime(v))
    .sort()[0];

  // Keep ephemeral child keys grouped right beneath their parent key.
  const byId = new Map<string, Values>();
  for (const row of rows) byId.set(String(row.ID ?? ""), row);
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
    const state = classify(row);
    if (statusFilter === "active" && !state.active) return false;
    if (statusFilter === "ephemeral" && !state.ephemeral) return false;
    if (statusFilter === "revoked" && !state.revoked) return false;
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
            Virtual keys
          </h1>
          <p id="description">
            Issue client tokens, enforce per-key limits, and manage rotations or
            ephemeral child keys.
          </p>
        </div>
        {canIssue && (
          <div className="page-primary-action">
            <button
              type="button"
              className="primary"
              onClick={() => open({ action: "key.issue" })}
            >
              Issue virtual key
            </button>
          </div>
        )}
      </div>

      <div className="kpi-grid">
        <KpiCard
          label="Active keys"
          value={formatNumber(activeRows.length)}
          caption={`${primaryActive} primary · ${ephemeralActive} ephemeral`}
        />
        <KpiCard
          label="Scheduled rotations"
          value={formatNumber(scheduledRotations.length)}
          caption={
            nextRotation
              ? `Next: ${formatDateTime(nextRotation)}`
              : "None scheduled"
          }
        />
        <KpiCard
          label="Revoked keys"
          value={formatNumber(revokedCount)}
          caption="Retained for audit"
        />
      </div>

      {rows.length === 0 ? (
        <EmptyState
          title="No records yet"
          description={
            canIssue
              ? "Select “Issue virtual key” above to create your first client API key."
              : "Refresh after a workspace administrator issues virtual keys."
          }
        />
      ) : (
        <article className="table-card">
          <div className="table-toolbar">
            <div className="row grow">
              <SearchInput
                id="filter-virtual-keys"
                label="Filter virtual keys"
                placeholder="Filter virtual keys…"
                value={filter}
                onChange={setFilter}
              />
              <FilterPills
                label="Key status filter"
                value={statusFilter}
                onChange={setStatusFilter}
                options={[
                  { value: "all", label: "All" },
                  { value: "active", label: "Active" },
                  { value: "ephemeral", label: "Ephemeral" },
                  { value: "revoked", label: "Revoked" },
                ]}
              />
            </div>
            <Badge>
              {matches.length} key{matches.length === 1 ? "" : "s"}
            </Badge>
          </div>

          <div
            className="scroll"
            tabIndex={0}
            role="region"
            aria-label="Virtual keys table"
          >
            <table>
              <thead>
                <tr>
                  <th>Key</th>
                  <th>Status</th>
                  <th>Grants</th>
                  <th>Limits</th>
                  <th>Rotation / Expiry</th>
                  <th className="cell-actions">Actions</th>
                </tr>
              </thead>
              <tbody>
                {matches.map((row) => {
                  const id = String(row.ID ?? "");
                  const name = String(row.Name || id);
                  const state = classify(row);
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
                      ? `${formatMicroUSD(row.MicroUSD)} cap`
                      : null,
                    typeof row.Requests === "number" && row.Requests > 0
                      ? `${formatCompactTokens(row.Requests)} req`
                      : null,
                    typeof row.Tokens === "number" && row.Tokens > 0
                      ? `${formatCompactTokens(row.Tokens)} tok`
                      : null,
                  ].filter(Boolean);

                  return (
                    <tr key={id}>
                      <td>
                        <div
                          className={
                            state.ephemeral
                              ? "cell-stack cell-indent"
                              : "cell-stack"
                          }
                        >
                          <div className="row">
                            <span className="cell-strong">
                              {state.ephemeral ? `↳ ${name}` : name}
                            </span>
                            {state.ephemeral && (
                              <Badge tone={BadgeTone.Accent}>Ephemeral</Badge>
                            )}
                          </div>
                          <span className="caption cell-mono">
                            {state.ephemeral
                              ? [
                                  `parent: ${String(parentRow?.Name || row.ParentID)}`,
                                  row.RunID
                                    ? `run: ${String(row.RunID)}`
                                    : null,
                                ]
                                  .filter(Boolean)
                                  .join(" · ")
                              : [
                                  id,
                                  row.Owner
                                    ? `owner: ${String(row.Owner)}`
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
                            state.revoked
                              ? BadgeTone.Danger
                              : state.expired
                                ? BadgeTone.Warning
                                : BadgeTone.Success
                          }
                        >
                          {state.revoked
                            ? "Revoked"
                            : state.expired
                              ? "Expired"
                              : "Active"}
                        </Badge>
                      </td>
                      <td>
                        {state.revoked ? (
                          <span className="caption">—</span>
                        ) : grantsNothing ? (
                          <Badge tone={BadgeTone.Warning}>Grants nothing</Badge>
                        ) : grants.length === 0 ? (
                          <Badge>All aliases</Badge>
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
                        {state.revoked || limitParts.length === 0 ? (
                          <span className="caption">
                            {state.revoked ? "—" : "Workspace defaults"}
                          </span>
                        ) : (
                          limitParts.join(" · ")
                        )}
                      </td>
                      <td>
                        {state.revoked ? (
                          <span className="caption">
                            Revoked {formatDateShort(row.RevokedAt)}
                          </span>
                        ) : hasScheduledRotation ? (
                          <Badge tone={BadgeTone.Accent}>
                            Scheduled · {formatDateTime(rotation.At)}
                          </Badge>
                        ) : !isZeroTime(row.ExpiresAt) ? (
                          <span className="caption">
                            Expires {formatRelativeTime(row.ExpiresAt)}
                          </span>
                        ) : (
                          <span className="caption">No expiration</span>
                        )}
                      </td>
                      <td className="cell-actions">
                        <div className="row row-end">
                          {state.active &&
                            !state.ephemeral &&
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
                                Rotate
                              </button>
                            )}
                          {state.active &&
                            !state.ephemeral &&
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
                                Edit
                              </button>
                            )}
                          <button
                            type="button"
                            className="link"
                            aria-label={`Inspect ${name}`}
                            onClick={() => open({ row, page: "Virtual keys" })}
                          >
                            Inspect
                          </button>
                          {state.active &&
                            canOperate("key.revoke", permissions) && (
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
                                Revoke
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
  { field: "AllowNames", label: "Allowed tool names", allowlist: true },
  { field: "DenyNames", label: "Denied tool names", allowlist: false },
  { field: "AllowTypes", label: "Allowed tool types", allowlist: true },
  { field: "DenyTypes", label: "Denied tool types", allowlist: false },
];

// A guard pattern can contain the text that it matches, such as a leaked token,
// so this page never renders patterns, not even in the raw JSON.
function maskGuardPatterns(policy: Values): Values {
  return JSON.parse(
    JSON.stringify(policy, (key, item) =>
      key === "Pattern" ? secretMask : item,
    ),
  ) as Values;
}

function guardSettings(policy: Values) {
  const guard = asRecord(policy.Guard);
  const settings: { label: string; entries: string[] }[] = [];
  const rules = asArray<Values>(guard.Rules);
  if (rules.length > 0) {
    settings.push({
      label: "Content rules",
      entries: rules.map((rule) => `${rule.ID} · ${rule.Action}`),
    });
  }
  for (const { field, label, allowlist } of guardToolLists) {
    const list = guard[field];
    // An empty allowlist denies all tools. An empty denylist has no effect.
    if (Array.isArray(list) && (allowlist || list.length > 0)) {
      settings.push({ label, entries: list as string[] });
    }
  }
  return settings;
}

export function PoliciesPage({
  session,
  permissions,
  data,
  open,
}: PageContext) {
  const [scopeMode, setScopeMode] = useState<"workspace" | "key">("workspace");
  const [selectedKey, setSelectedKey] = useState("");
  const [keysList, setKeysList] = useState<Values[]>([]);
  const [keyPolicy, setKeyPolicy] = useState<Values | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const canManage = canOperate("policy.set", permissions);

  useEffect(() => {
    if (!session.Workspace || !permissions.includes("view")) return;
    if (!pageDefinition("Virtual keys")) return;
    const controller = new AbortController();
    execute(session, "key.list", {}, controller.signal)
      .then((res) => {
        if (!controller.signal.aborted) setKeysList(asArray<Values>(res.data));
      })
      .catch(() => {
        // Optional helper dropdown; manual key entry still works.
      });
    return () => controller.abort();
  }, [session, permissions]);

  // Only the latest selection may set the panel, the error and the busy state.
  const policyRequest = useRef<AbortController | null>(null);

  async function inspectKeyPolicy(keyId: string) {
    policyRequest.current?.abort();
    const controller = new AbortController();
    policyRequest.current = controller;
    setSelectedKey(keyId);
    // Never show the policy of one key under another one.
    setKeyPolicy(null);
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
      if (!controller.signal.aborted) setError(friendly(err));
    } finally {
      if (!controller.signal.aborted) setBusy(false);
    }
  }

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
          ? "Workspace policy"
          : policy.Key
            ? `Parent key policy: ${String(policy.Key)}`
            : "Parent key policy",
      settings: guardSettings(policy),
    })),
    { label: "Virtual key policy", settings: guardSettings(direct) },
  ].filter((layer) => layer.settings.length > 0);
  const allowedModels = asArray<string>(effective.Models);
  const allowedProviders = asArray<string>(effective.Providers);
  const priorities = Object.keys(asRecord(queue.Priorities));

  const budgetDisplay =
    typeof mergedLimits.Budget === "number" && mergedLimits.Budget > 0
      ? formatMicroUSD(mergedLimits.Budget)
      : "Unlimited";
  const rpmDisplay =
    typeof mergedLimits.RPM === "number" && mergedLimits.RPM > 0
      ? formatNumber(mergedLimits.RPM)
      : "Unlimited";
  const concurrencyDisplay =
    typeof mergedLimits.Concurrency === "number" && mergedLimits.Concurrency > 0
      ? formatNumber(mergedLimits.Concurrency)
      : "Unlimited";
  const tokenCapDisplay =
    typeof mergedLimits.Tokens === "number" && mergedLimits.Tokens > 0
      ? formatNumber(mergedLimits.Tokens)
      : typeof mergedLimits.Requests === "number" && mergedLimits.Requests > 0
        ? `${formatNumber(mergedLimits.Requests)} req`
        : "Unlimited";

  return (
    <>
      <div className="page-header">
        <div className="page-title-group">
          <h1 id="title" tabIndex={-1}>
            Policies
          </h1>
          <p id="description">
            Inspect effective workspace or virtual key limits, access rules, and
            guardrails.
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
                Clear cache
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
              Replace policy
            </button>
          </div>
        )}
      </div>

      <article className="scope-bar">
        <div className="row">
          <div
            className="segmented-inline"
            role="group"
            aria-label="Policy scope"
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
              Workspace default
            </button>
            <button
              type="button"
              className={
                scopeMode === "key" ? "seg-btn seg-btn-active" : "seg-btn"
              }
              aria-pressed={scopeMode === "key"}
              onClick={() => setScopeMode("key")}
            >
              Virtual key effective
            </button>
          </div>
          {scopeMode === "key" && (
            <select
              aria-label="Select virtual key to inspect"
              className="toolbar-select"
              value={selectedKey}
              onChange={(e) => void inspectKeyPolicy(e.target.value)}
            >
              <option value="">Choose a virtual key…</option>
              {keysList.map((k) => (
                <option key={String(k.ID)} value={String(k.ID)}>
                  {String(k.Name || k.ID)} ({String(k.ID)})
                </option>
              ))}
            </select>
          )}
        </div>
        <div className="row">
          {busy ? (
            <Badge tone={BadgeTone.Accent}>Loading policy…</Badge>
          ) : (
            <Badge tone={BadgeTone.Success} dot>
              Effective policy active
            </Badge>
          )}
          <button
            type="button"
            className="ghost small"
            onClick={() => open({ action: "policy.get" })}
          >
            Lookup by ID
          </button>
        </div>
      </article>

      {error && (
        <p className="notice" role="alert">
          {error}
        </p>
      )}

      <div className="policy-grid">
        <article className="surface-card">
          <h2>Effective limits</h2>
          <div className="stat-tile-grid">
            <div className="stat-tile">
              <span className="stat-tile-label">Budget</span>
              <strong className="stat-tile-value">{budgetDisplay}</strong>
            </div>
            <div className="stat-tile">
              <span className="stat-tile-label">Requests / min (RPM)</span>
              <strong className="stat-tile-value">{rpmDisplay}</strong>
            </div>
            <div className="stat-tile">
              <span className="stat-tile-label">Concurrency limit</span>
              <strong className="stat-tile-value">{concurrencyDisplay}</strong>
            </div>
            <div className="stat-tile">
              <span className="stat-tile-label">Token / Request cap</span>
              <strong className="stat-tile-value">{tokenCapDisplay}</strong>
            </div>
          </div>
        </article>

        <article className="surface-card">
          <h2>Access &amp; routing rules</h2>
          <dl className="kv-compact">
            <div className="kv-row">
              <dt>Allowed models</dt>
              <dd className="pill-list">
                {allowedModels.length > 0 ? (
                  allowedModels.map((m) => <Badge key={m}>{m}</Badge>)
                ) : (
                  <Badge>All workspace aliases</Badge>
                )}
              </dd>
            </div>
            <div className="kv-row">
              <dt>Allowed providers</dt>
              <dd className="pill-list">
                {allowedProviders.length > 0 ? (
                  allowedProviders.map((p) => <Badge key={p}>{p}</Badge>)
                ) : (
                  <Badge>All configured providers</Badge>
                )}
              </dd>
            </div>
            <div className="kv-row">
              <dt>Local-only enforcement</dt>
              <dd>
                <Badge
                  tone={
                    effective.LocalOnly ? BadgeTone.Success : BadgeTone.Neutral
                  }
                >
                  {effective.LocalOnly ? "Enabled" : "Disabled"}
                </Badge>
              </dd>
            </div>
          </dl>
        </article>

        <article className="surface-card">
          <h2>Content &amp; tool guardrails</h2>
          {guardLayers.length === 0 ? (
            <p className="caption mt-sm">
              No custom content or tool guard rules are configured for this
              scope.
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
                            None: all tool calls are denied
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
          <h2>Queue &amp; priority</h2>
          <dl className="kv-compact">
            <div className="kv-row">
              <dt>Priority classes</dt>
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
                  <Badge>Default</Badge>
                )}
              </dd>
            </div>
            <div className="kv-row">
              <dt>Max queue depth</dt>
              <dd className="tabular">
                {typeof queue.Depth === "number" && queue.Depth > 0
                  ? `${formatNumber(queue.Depth)} requests`
                  : "Default"}
              </dd>
            </div>
            <div className="kv-row">
              <dt>Queue deadline</dt>
              <dd className="tabular">
                {typeof queue.MaxWaitSeconds === "number" &&
                queue.MaxWaitSeconds > 0
                  ? `${queue.MaxWaitSeconds} s`
                  : "Default"}
              </dd>
            </div>
          </dl>
        </article>
      </div>

      <article className="surface-card">
        <div className="card-header-compact">
          <RawJsonDetails
            value={activePolicy}
            summary={`Inheritance breakdown & Raw JSON (${Math.max(1, inherited.length)} layer${inherited.length <= 1 ? "" : "s"} active)`}
          />
        </div>
      </article>
    </>
  );
}
