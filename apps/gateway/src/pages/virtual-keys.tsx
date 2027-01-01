// SPDX-License-Identifier: Apache-2.0
import { useState } from "react";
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
} from "../format";
import { plural, t } from "../i18n";
import { canOperate, type Values } from "../operations";
import { Badge, EmptyState, FilterPills, KpiCard, SearchInput } from "../ui";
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

function capParts(key: Values): string[] {
  return [
    typeof key.MicroUSD === "number" && key.MicroUSD > 0
      ? t("keys.cap", { microUSD: formatMicroUSD(key.MicroUSD) })
      : null,
    typeof key.Requests === "number" && key.Requests > 0
      ? t("keys.req", { requests: formatNumber(key.Requests) })
      : null,
    typeof key.Tokens === "number" && key.Tokens > 0
      ? t("keys.tok", { tokens: formatCompactTokens(key.Tokens) })
      : null,
  ].filter((part): part is string => Boolean(part));
}

// The Gateway intersects an ephemeral key's grants with its parent key when
// it inspects the key, so a parent grant change must also reflect on the
// child rows. An omitted (null) list inherits the other side, while an
// explicit empty list grants nothing.
function intersectGrants(parent: unknown, child: unknown): unknown {
  if (!Array.isArray(parent)) return child;
  if (!Array.isArray(child)) return parent;
  return (child as string[]).filter((item) =>
    (parent as string[]).includes(item),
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
                  const parentRow = row.ParentID
                    ? byId.get(String(row.ParentID))
                    : undefined;
                  // A child key effectively grants only what both it and its
                  // parent allow. An omitted (null) list inherits the other
                  // side, but an explicit empty list grants nothing.
                  const modelsList = parentRow
                    ? intersectGrants(parentRow.Models, row.Models)
                    : row.Models;
                  const providersList = parentRow
                    ? intersectGrants(parentRow.Providers, row.Providers)
                    : row.Providers;
                  const models = asArray<string>(modelsList);
                  const providers = asArray<string>(providersList);
                  const grants = [
                    ...models.map((name) => ({ kind: t("page.models"), name })),
                    ...providers.map((name) => ({
                      kind: t("page.providers"),
                      name,
                    })),
                  ];
                  const grantsNothing = [modelsList, providersList].some(
                    (list) => Array.isArray(list) && list.length === 0,
                  );
                  const rotation = asRecord(row.Rotation);
                  const hasScheduledRotation = isRotationPending(rotation);

                  const limitParts = capParts(row);
                  // The Gateway enforces both the ephemeral key's own caps and
                  // the caps of its active primary parent.
                  const parentCaps =
                    parentRow &&
                    !parentRow.ParentID &&
                    parentRow.Owner === row.Owner &&
                    statuses.get(parentRow) === VirtualKeyStatus.Active
                      ? capParts(parentRow)
                      : [];
                  const shownLimits = [
                    ...limitParts,
                    ...(parentCaps.length > 0
                      ? [
                          t("keys.inheritedLimits", {
                            limits: parentCaps.join(" · "),
                          }),
                        ]
                      : []),
                  ];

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
                                  id,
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
                            {grants.slice(0, 3).map(({ kind, name }) => (
                              <Badge key={`${kind}:${name}`}>
                                {kind}: {name}
                              </Badge>
                            ))}
                            {grants.length > 3 && (
                              <Badge>+{grants.length - 3}</Badge>
                            )}
                          </div>
                        )}
                      </td>
                      <td className="tabular">
                        {revoked || shownLimits.length === 0 ? (
                          <span className="caption">
                            {revoked ? "—" : t("keys.workspaceDefaults")}
                          </span>
                        ) : (
                          shownLimits.join(" · ")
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
                                aria-label={`${t("common.rotate")} ${name} (${id})`}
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
                                aria-label={`${t("common.edit")} ${name} (${id})`}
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
                            aria-label={`${t("keys.inspect", { name })} (${id})`}
                            onClick={() => open({ row, page: "Virtual keys" })}
                          >
                            {t("common.inspect")}
                          </button>
                          {active && canOperate("key.revoke", permissions) && (
                            <button
                              type="button"
                              className="danger-subtle small"
                              aria-label={`${t("common.revoke")} ${name} (${id})`}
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
