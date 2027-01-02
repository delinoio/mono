// SPDX-License-Identifier: Apache-2.0
import { useEffect, useRef, useState } from "react";
import { AccountStatus } from "../accounts";
import {
  asArray,
  asRecord,
  BadgeTone,
  formatCompactTokens,
  formatDateTime,
  formatNumber,
  isZeroTime,
  redactValue,
} from "../format";
import { canOperate, getHost, type Values } from "../operations";
import { deadline, useRefreshAt } from "../refresh-at";
import { type MessageKey, plural, t } from "../i18n";
import { Badge, EmptyState, KpiCard, SearchInput } from "../ui";
import type { PageContext } from "./types";
import { ALL_PROVIDERS } from "./provider-filter";

/* ==========================================================================
   Provider Keys Page
   ========================================================================== */

enum KeyState {
  Active = "active",
  Cooldown = "cooldown",
  Error = "error",
  Reconnect = "reconnect",
}

const keyTones: Record<KeyState, BadgeTone> = {
  [KeyState.Active]: BadgeTone.Success,
  [KeyState.Cooldown]: BadgeTone.Warning,
  [KeyState.Error]: BadgeTone.Danger,
  [KeyState.Reconnect]: BadgeTone.Danger,
};

const keyLabels: Record<KeyState, MessageKey> = {
  [KeyState.Active]: "routing.stateActive",
  [KeyState.Cooldown]: "routing.stateCooldown",
  [KeyState.Error]: "routing.stateError",
  [KeyState.Reconnect]: "routing.stateReconnect",
};

/** Why the gateway does not use a key now, by `Block.Reason`. */
const blockReasons: Record<string, MessageKey | undefined> = {
  throttled: "routing.blockThrottled",
  unauthorized: "routing.blockUnauthorized",
  exhausted: "routing.blockExhausted",
};

function keyState(row: Values, now: number): KeyState {
  const until = asRecord(row.Block).Until;
  if (!isZeroTime(until) && Date.parse(String(until)) > now)
    return KeyState.Cooldown;
  // The gateway records an attempt each time it resolves the secret. A key
  // without an attempt has not failed.
  const { Verified, LastAttempt } = asRecord(row.Status);
  if (!Verified && !isZeroTime(LastAttempt)) return KeyState.Error;
  // The same status as on Accounts, for example after the vendor's usage check
  // rejected the key.
  return row.AccountStatus === AccountStatus.Reconnect
    ? KeyState.Reconnect
    : KeyState.Active;
}

/**
 * The keys that the Gateway can use now: without a cooldown, a failed attempt
 * or a need to reconnect. Overview counts them like the Provider keys page.
 */
export function usableKeyCount(rows: Values[], now: number): number {
  return rows.filter((row) => keyState(row, now) === KeyState.Active).length;
}

export function useCredentialClock(rows: readonly Values[] = []) {
  return useRefreshAt(
    rows.flatMap((row) => {
      const quota = asRecord(row.Quota);
      return [
        deadline(asRecord(row.Block).Until),
        deadline(quota.RequestsReset),
        deadline(quota.TokensReset),
      ];
    }),
  );
}

/** A remaining quota counter and its own reset time, or null once it expired. */
function liveQuotaCounter(value: unknown, reset: unknown, now: number) {
  return value != null && now < deadline(reset) ? value : null;
}

function supportedProviders(row: Values): string[] {
  return [row.Provider, ...asArray<unknown>(row.Endpoints)]
    .map((provider) => String(provider ?? ""))
    .filter(Boolean);
}

export function ProviderKeysPage({
  directory,
  permissions,
  data,
  open,
}: PageContext) {
  const [filter, setFilter] = useState("");
  const [providerFilter, setProviderFilter] = useState(ALL_PROVIDERS);
  // A revoke acknowledged by the server removes the key from the table before
  // the workspace refresh completes. Keep that removal while a failed refresh
  // leaves the earlier list in place, and clear it when a successful refresh
  // delivers a new list.
  const [removedNames, setRemovedNames] = useState<ReadonlySet<string>>(
    () => new Set(),
  );
  useEffect(() => {
    setRemovedNames((current) => (current.size === 0 ? current : new Set()));
  }, [data]);
  const tableScroll = useRef<HTMLDivElement>(null);
  const rows = asArray<Values>(data).filter(
    (row) => !removedNames.has(String(row.Name ?? "")),
  );
  const hasRows = rows.length > 0;
  const now = useCredentialClock(rows);
  const canManageKeys = canOperate("credential.set", permissions);

  useEffect(() => {
    const region = tableScroll.current;
    if (!hasRows || region === null) return;
    if (typeof ResizeObserver === "undefined") return;
    let lastWidth = -1;
    // A narrower scroll viewport keeps its previous horizontal offset, so the
    // focused action can become clipped. When the viewport width changes,
    // bring the focused control back into view.
    const observer = new ResizeObserver((entries) => {
      const entry = entries[entries.length - 1];
      if (entry === undefined) return;
      const width = entry.contentRect.width;
      if (width === lastWidth) return;
      lastWidth = width;
      const focused = document.activeElement;
      if (
        focused instanceof HTMLElement &&
        focused !== region &&
        region.contains(focused)
      ) {
        focused.scrollIntoView({ block: "nearest", inline: "nearest" });
      }
    });
    observer.observe(region);
    return () => observer.disconnect();
  }, [hasRows]);

  const providers = Array.from(
    new Set(rows.flatMap(supportedProviders)),
  ).sort();
  const allProvidersLabel = t("common.allProviders");
  // A revoke can remove the last key of the selected provider. Without its
  // option, the select would show "All providers" while the table stays
  // filtered, so the filter goes away with the option.
  if (providerFilter !== ALL_PROVIDERS && !providers.includes(providerFilter))
    setProviderFilter(ALL_PROVIDERS);
  // Match the routing home: a quota pool belongs to its primary provider,
  // owner and group, so shared and owned pools with the same group differ.
  const quotaGroups = new Set(
    rows
      .filter((row) => String(row.QuotaGroup ?? ""))
      .map((row) =>
        JSON.stringify([
          String(row.Provider ?? ""),
          String(row.Owner ?? ""),
          String(row.QuotaGroup),
        ]),
      ),
  );
  const states = rows.map((row) => keyState(row, now));
  const coolingCount = states.filter((s) => s === KeyState.Cooldown).length;
  const failedCount = states.filter((s) => s === KeyState.Error).length;
  const reconnectCount = states.filter((s) => s === KeyState.Reconnect).length;
  const activeCount = rows.length - coolingCount - failedCount - reconnectCount;

  const query = filter.trim().toLowerCase();
  const matches = rows.filter((row) => {
    if (
      providerFilter !== ALL_PROVIDERS &&
      !supportedProviders(row).includes(providerFilter)
    )
      return false;
    if (!query) return true;
    return `${row.Name ?? ""} ${supportedProviders(row).join(" ")} ${row.Account ?? ""} ${row.QuotaGroup ?? ""}`
      .toLowerCase()
      .includes(query);
  });

  function revokeKey(name: string) {
    open({
      action: "credential.revoke",
      initial: { Name: name },
      onSuccess: ({ Name }) => {
        const revoked = String(Name ?? "");
        if (!revoked) return;
        setRemovedNames((current) => new Set(current).add(revoked));
      },
    });
  }

  return (
    <>
      <div className="page-header">
        <div className="page-title-group">
          <h1 id="title" tabIndex={-1}>
            {t("providerKeys.providerKeys")}
          </h1>
          <p id="description">
            {t("providerKeys.registerUpstreamCredentialsSeparatelyFrom")}
          </p>
        </div>
        {canManageKeys && (
          <div className="page-primary-action">
            <button
              type="button"
              className="primary"
              onClick={() => open({ action: "credential.set" })}
            >
              {t("providerKeys.saveProviderKey")}
            </button>
          </div>
        )}
      </div>

      <div className="kpi-grid">
        <KpiCard
          label={t("providerKeys.registeredKeys")}
          value={formatNumber(rows.length)}
          caption={plural(
            "providerKeys.acrossProvidersCount",
            providers.length,
          )}
          icon="M5 10h14v11H5zM8 10V7a4 4 0 018 0v3M12 14v3"
        />
        <KpiCard
          label={t("providerKeys.activeCredentials")}
          value={formatNumber(activeCount)}
          caption={
            [
              coolingCount > 0 &&
                t("providerKeys.coolingDown", {
                  coolingCount: formatNumber(coolingCount),
                }),
              failedCount > 0 &&
                t("providerKeys.failed", {
                  failedCount: formatNumber(failedCount),
                }),
              reconnectCount > 0 &&
                plural("providerKeys.needToReconnectCount", reconnectCount),
            ]
              .filter(Boolean)
              .join(" · ") || t("providerKeys.noneInCooldown")
          }
          icon="M9 12l2 2 4-4m6 2a9 9 0 11-18 0 9 9 0 0118 0z"
        />
        <KpiCard
          label={t("providerKeys.quotaGroups")}
          value={formatNumber(quotaGroups.size)}
          caption={t("providerKeys.sharedUpstreamPools")}
          icon="M3 6l9-4 9 4-9 4zM3 12l9 4 9-4M3 18l9 4 9-4"
        />
      </div>

      {rows.length === 0 ? (
        <EmptyState
          title={t("common.noRecordsYet")}
          description={
            canManageKeys
              ? t(
                  getHost()
                    ? "routing.registerSecret"
                    : "routing.registerSecretOrReference",
                )
              : t("providerKeys.refreshAfterAWorkspaceAdministrator")
          }
        />
      ) : (
        <>
          <article className="table-card">
            <div className="table-toolbar">
              <div className="row grow">
                <SearchInput
                  id="filter-provider-keys"
                  label={t("providerKeys.filterProviderKeys")}
                  placeholder={t("providerKeys.filterProviderKeysPlaceholder")}
                  value={filter}
                  onChange={setFilter}
                />
                <select
                  aria-label={t("providerKeys.filterByProvider")}
                  className="toolbar-select"
                  value={providerFilter}
                  onChange={(e) => setProviderFilter(e.target.value)}
                >
                  <option value={ALL_PROVIDERS}>{allProvidersLabel}</option>
                  {providers.map((p) => (
                    <option key={p} value={p}>
                      {p === allProvidersLabel
                        ? t("providerKeys.providerOption", { provider: p })
                        : p}
                    </option>
                  ))}
                </select>
              </div>
              <Badge>
                {plural("providerKeys.credentials", matches.length)}
              </Badge>
            </div>
            <div
              ref={tableScroll}
              className="scroll provider-keys-scroll"
              tabIndex={0}
              role="region"
              aria-label={t("providerKeys.providerKeysTable")}
            >
              <table>
                <thead>
                  <tr>
                    <th>{t("providerKeys.keyName")}</th>
                    <th>{t("common.provider")}</th>
                    <th>{t("common.status")}</th>
                    <th>{t("providerKeys.quotaAndCooldown")}</th>
                    <th>{t("common.scope")}</th>
                    <th className="cell-actions">{t("common.actions")}</th>
                  </tr>
                </thead>
                <tbody>
                  {matches.map((row) => {
                    const safe = redactValue(row);
                    const name = String(safe.Name ?? "");
                    const provider = String(safe.Provider ?? "");
                    const ownsKey =
                      Boolean(safe.Owner) && safe.Owner === directory.Actor;
                    const canRotateKey =
                      canManageKeys && (!safe.Owner || ownsKey);
                    const statusObj = asRecord(safe.Status);
                    const quota = asRecord(safe.Quota);
                    const state = keyState(safe, now);
                    const inCooldown = state === KeyState.Cooldown;
                    const block = inCooldown
                      ? blockReasons[String(asRecord(safe.Block).Reason)]
                      : undefined;

                    const reqLeft = liveQuotaCounter(
                      quota.Requests,
                      quota.RequestsReset,
                      now,
                    );
                    const tokLeft = liveQuotaCounter(
                      quota.Tokens,
                      quota.TokensReset,
                      now,
                    );
                    const models = asArray(safe.Models);
                    const keys = asArray(safe.Keys);
                    const users = asArray(safe.Users);

                    const metaBits = [
                      safe.Account
                        ? t("providerKeys.acct", {
                            account: String(safe.Account),
                          })
                        : null,
                      safe.QuotaGroup
                        ? t("providerKeys.group", {
                            quotaGroup: String(safe.QuotaGroup),
                          })
                        : null,
                      typeof statusObj.Mask === "string"
                        ? statusObj.Mask
                        : "••••••••",
                    ].filter(Boolean);

                    return (
                      <tr key={`${provider}/${name}`}>
                        <td>
                          <div className="cell-stack">
                            <span className="cell-strong">{name}</span>
                            <span className="caption cell-mono">
                              {metaBits.join(" · ")}
                            </span>
                          </div>
                        </td>
                        <td>
                          <Badge>{provider}</Badge>
                        </td>
                        <td>
                          <div className="cell-stack">
                            <div>
                              <Badge tone={keyTones[state]} dot>
                                {t(keyLabels[state])}
                              </Badge>
                            </div>
                            {block && (
                              <span className="caption">{t(block)}</span>
                            )}
                          </div>
                        </td>
                        <td>
                          {inCooldown ? (
                            <span className="text-warning tabular">
                              {t("providerKeys.until", {
                                cooldownUntil: formatDateTime(
                                  asRecord(safe.Block).Until,
                                  { second: "2-digit" },
                                ),
                              })}
                            </span>
                          ) : reqLeft != null || tokLeft != null ? (
                            <span className="tabular">
                              {t("routing.quotaLeft", {
                                quota: [
                                  reqLeft != null
                                    ? t("routing.quotaRequests", {
                                        requests: formatNumber(reqLeft),
                                      })
                                    : null,
                                  tokLeft != null
                                    ? t("routing.quotaTokens", {
                                        // The compact format shows 0 as
                                        // unknown, but a counter at 0 is
                                        // exhausted.
                                        tokens:
                                          tokLeft === 0
                                            ? formatNumber(tokLeft)
                                            : formatCompactTokens(tokLeft),
                                      })
                                    : null,
                                ]
                                  .filter(Boolean)
                                  .join(" · "),
                              })}
                            </span>
                          ) : (
                            <span className="caption">
                              {t("providerKeys.unknownNoRecentProbe")}
                            </span>
                          )}
                        </td>
                        <td>
                          <div className="pill-list">
                            {models.length === 0 &&
                            keys.length === 0 &&
                            users.length === 0 ? (
                              <Badge>{t("providerKeys.allModels")}</Badge>
                            ) : (
                              <>
                                {models.length > 0 && (
                                  <Badge>
                                    {plural(
                                      "providerKeys.modelsCount",
                                      models.length,
                                    )}
                                  </Badge>
                                )}
                                {keys.length > 0 && (
                                  <Badge>
                                    {plural(
                                      "providerKeys.keysCount",
                                      keys.length,
                                    )}
                                  </Badge>
                                )}
                                {users.length > 0 && (
                                  <Badge>
                                    {plural(
                                      "providerKeys.usersCount",
                                      users.length,
                                    )}
                                  </Badge>
                                )}
                              </>
                            )}
                          </div>
                        </td>
                        <td className="cell-actions">
                          <div className="row row-end">
                            {canRotateKey && (
                              <button
                                type="button"
                                className="link"
                                aria-label={t("providerKeys.rotate", { name })}
                                onClick={() =>
                                  open({
                                    action: "credential.set",
                                    credentialRotation: {
                                      provider,
                                      name,
                                      account: String(safe.Account ?? ""),
                                    },
                                    initial: {
                                      // The owner confirms their own account
                                      // again with each new key.
                                      ...(ownsKey && {
                                        OwnAccount: "true",
                                      }),
                                    },
                                  })
                                }
                              >
                                {t("common.rotate")}
                              </button>
                            )}
                            <button
                              type="button"
                              className="link"
                              aria-label={t("providerKeys.inspect", { name })}
                              onClick={() =>
                                open({ row, page: "Provider keys" })
                              }
                            >
                              {t("common.inspect")}
                            </button>
                            {canOperate("credential.revoke", permissions) && (
                              <button
                                type="button"
                                className="danger-subtle small"
                                aria-label={t("providerKeys.revoke", { name })}
                                onClick={() => revokeKey(name)}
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
          <p className="caption">
            {t("providerKeys.secretsAreNeverDisplayedAfter")}
          </p>
        </>
      )}
    </>
  );
}
