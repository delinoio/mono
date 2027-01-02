// SPDX-License-Identifier: Apache-2.0
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import {
  type Account,
  AccountStatus,
  formatMoney,
  formatRenewal,
  formatWait,
  type Overview,
  percentLeft,
  type Pool,
  PoolStrategy,
  type Preset,
  servicePreset,
  strategyLabels,
  UsageSource,
  type UsageWindow,
  WindowKind,
  windowLabels,
} from "../accounts";
import { asArray, asRecord, BadgeTone, formatDecimal } from "../format";
import {
  canOperate,
  execute,
  friendly,
  type Directory,
  type Values,
} from "../operations";
import { type MessageKey, plural, t } from "../i18n";
import { Badge, EmptyState, KpiCard } from "../ui";
import type { DialogView } from "../dialog";
import { deadline, useRefreshAt } from "../refresh-at";
import type { PageContext } from "./types";

function normalizedBaseURL(value: string) {
  return value.replace(/\/+$/, "").replace(/\/v1$/, "");
}

const statusBadges: Record<
  AccountStatus,
  [label: MessageKey, tone: BadgeTone] | undefined
> = {
  [AccountStatus.Active]: ["accounts.statusActive", BadgeTone.Success],
  [AccountStatus.Waiting]: ["accounts.statusWaiting", BadgeTone.Warning],
  [AccountStatus.Reconnect]: ["accounts.statusReconnect", BadgeTone.Danger],
  [AccountStatus.Exhausted]: ["accounts.statusExhausted", BadgeTone.Danger],
  [AccountStatus.Unknown]: ["accounts.statusUnknown", BadgeTone.Neutral],
};

const windowOrder = Object.values(WindowKind);

/** An account without any use can still serve its first request. */
function serves({ Status }: Account) {
  return Status === AccountStatus.Active || Status === AccountStatus.Unknown;
}

function availability(accounts: Account[]) {
  const count = (status: AccountStatus) =>
    accounts.filter((account) => account.Status === status).length;
  const waiting = count(AccountStatus.Waiting);
  const exhausted = count(AccountStatus.Exhausted);
  const rejected = count(AccountStatus.Reconnect);
  const reasons = [
    waiting && plural("accounts.waitForAResetCount", waiting),
    exhausted && t("accounts.exhausted", { exhausted }),
    rejected && plural("accounts.needToReconnectCount", rejected),
  ].filter(Boolean);
  if (accounts.length === 0) return t("accounts.youHaveNoConnectedAccounts");
  return reasons.join(" · ") || t("accounts.allOfThemCanServe");
}

function windowLabel(kind: WindowKind) {
  // A window that the console does not know keeps its received name.
  const label: MessageKey | undefined = windowLabels[kind];
  return label ? t(label) : kind;
}

function windowName(kind: WindowKind) {
  return t("accounts.windowName", { window: windowLabel(kind) });
}

/** The soonest future recovery of an account or reset of a window with allowance. */
function nextReset(accounts: Account[], now: number) {
  const resets: { at: string; label: string }[] = [];
  for (const account of accounts) {
    const windows = account.Details?.Windows ?? [];
    if (account.Status === AccountStatus.Waiting && account.Until) {
      const at = account.Until;
      if (!(Date.parse(at) > now)) continue;
      const window = windows.find(
        ({ ResetsAt }) => ResetsAt && Date.parse(ResetsAt) === Date.parse(at),
      );
      const label = window
        ? windowName(window.Kind)
        : t("accounts.providerLimit");
      resets.push({ at, label: `${account.Key} · ${label}` });
    } else if (serves(account)) {
      for (const { Kind, PercentUsed, ResetsAt } of windows) {
        // An unknown balance is not a confirmed allowance, unlike zero used.
        if (
          ResetsAt &&
          Date.parse(ResetsAt) > now &&
          PercentUsed != null &&
          PercentUsed < 100
        )
          resets.push({
            at: ResetsAt,
            label: `${account.Key} · ${windowName(Kind)}`,
          });
      }
    }
  }
  return resets.sort((a, b) => Date.parse(a.at) - Date.parse(b.at)).at(0);
}

function markPartial(value: string, unpriced: number) {
  return unpriced > 0 ? t("accounts.partialValue", { value }) : value;
}

function usedVersusPaid(accounts: Account[]) {
  const compared = accounts.flatMap(({ Details }) =>
    Details?.ListValueUSD && Details.FeeUSD && Number(Details.FeeUSD) >= 0
      ? [Details]
      : [],
  );
  if (compared.length === 0)
    return { value: "—", caption: t("accounts.noAccountHasAKnown") };
  const used = compared.reduce((sum, d) => sum + Number(d.ListValueUSD), 0);
  const paid = compared.reduce((sum, d) => sum + Number(d.FeeUSD), 0);
  const unpriced = compared.reduce(
    (sum, d) => sum + (d.UnpricedRequests ?? 0),
    0,
  );
  const renewalCount = compared.filter(({ RenewsAt }) => RenewsAt).length;
  const mixedPeriods = renewalCount > 0 && renewalCount < compared.length;
  let ratioLabel: MessageKey = "accounts.valueAtListPrice";
  if (renewalCount === 0) ratioLabel = "accounts.valueLast30Days";
  else if (renewalCount === compared.length)
    ratioLabel = "accounts.valueThisCycle";
  const missing = accounts.length - compared.length;
  const amount = markPartial(formatMoney(used), unpriced);
  const ratio =
    paid > 0 && t(ratioLabel, { ratio: formatDecimal(used / paid, 1) });
  return {
    value: `${amount} / ${formatMoney(paid)}`,
    caption: [
      ratio && markPartial(ratio, unpriced),
      mixedPeriods && t("accounts.mixedUsagePeriods"),
      unpriced > 0 && plural("accounts.requestsWithoutListPrice", unpriced),
      missing && t("accounts.withoutFeeOrValue", { count: missing }),
    ]
      .filter(Boolean)
      .join(" · "),
  };
}

function PlanWindow({
  account,
  window,
  now,
}: {
  account: string;
  window: UsageWindow;
  now: number;
}) {
  const { PercentUsed: used, ResetsAt } = window;
  const estimated = used != null && window.Source === UsageSource.Estimated;
  const expired = Boolean(ResetsAt && Date.parse(ResetsAt) <= now);
  const label = windowLabel(window.Kind);
  const left =
    used == null
      ? t("accounts.useUnknown")
      : t(
          estimated ? "accounts.percentLeftEstimated" : "accounts.percentLeft",
          { percent: percentLeft(used) },
        );
  return (
    <div className="plan-window">
      <div className="plan-window-head">
        <span className="row">
          {label}
          {estimated && <Badge>{t("accounts.estimated")}</Badge>}
          {expired && (
            <Badge tone={BadgeTone.Warning}>{t("common.stale")}</Badge>
          )}
        </span>
        <span className="tabular">
          {left}
          {ResetsAt &&
            " · " + t("accounts.resets", { time: formatWait(ResetsAt, now) })}
        </span>
      </div>
      {used != null && (
        <meter
          className={
            used >= 100
              ? "share-meter plan-meter plan-meter-spent"
              : "share-meter plan-meter"
          }
          min={0}
          max={100}
          value={Math.min(100, used)}
          aria-label={t("accounts.windowOf", { window: label, account })}
          aria-valuetext={t(
            estimated ? "accounts.meterEstimated" : "accounts.meter",
            { used: 100 - percentLeft(used), left: percentLeft(used) },
          )}
        />
      )}
    </div>
  );
}

/** Why an account needs its person. The reason comes from `pool.list`. */
function reconnectReason(account: Account, reason = "", now: number) {
  const expires = account.Details?.ExpiresAt;
  if (expires && Date.parse(expires) <= now)
    return t("accounts.thisKeyExpired");
  switch (reason) {
    case "account_owner_unavailable":
      return t("accounts.confirmAgainThatThisIs");
    case "credential_unavailable":
      return t("accounts.theGatewayCouldNotRead");
    case "unauthorized":
      return t("accounts.theProviderRejectedThisKey");
  }
  return `${t("accounts.statusReconnect")}.`;
}

function AccountRow({
  account,
  peers,
  service,
  owner,
  reason,
  now,
  onReconnect,
}: {
  account: Account;
  /** The other accounts of the pool, or undefined outside a pool. */
  peers?: Account[];
  service: string;
  owner?: string;
  reason?: string;
  now: number;
  onReconnect?: () => void;
}) {
  const { Key, Status, Until, Details, IdleDays } = account;
  const badge = statusBadges[Status];
  const reconnecting = Status === AccountStatus.Reconnect;
  const windows = [...(Details?.Windows ?? [])].sort(
    (a, b) => windowOrder.indexOf(a.Kind) - windowOrder.indexOf(b.Kind),
  );
  const renews = Details?.RenewsAt;
  const listValue = Details?.ListValueUSD;
  const unpriced = Details?.UnpricedRequests ?? 0;
  const used = listValue
    ? markPartial(formatMoney(Number(listValue)), unpriced)
    : undefined;
  const fee = Details?.FeeUSD;

  const nextTry =
    Until && t("accounts.nextTry", { time: formatWait(Until, now) });

  let explanation = "";
  if (!Details) explanation = t("accounts.onlyTheOwnerSeesThe");
  else if (reconnecting) {
    explanation = reconnectReason(account, reason, now);
    if (peers)
      explanation +=
        " " +
        t(peers.some(serves) ? "accounts.peersServe" : "accounts.noPeerServes");
  } else if (Status === AccountStatus.Exhausted)
    explanation = [t("accounts.noAllowance"), nextTry]
      .filter(Boolean)
      .join(" ");
  else if (Status === AccountStatus.Waiting && Until)
    explanation =
      windows.length === 0
        ? [t("accounts.providerLimits"), nextTry].join(" ")
        : (nextTry ?? "");
  else if (windows.length === 0)
    explanation = t("accounts.noUsageWindowIsKnown");

  return (
    <li className="account-row">
      <div className="cell-stack">
        <h3 className="entity-name">{Key}</h3>
        <span className="caption">
          {[
            service,
            owner,
            renews && t("accounts.renews", { date: formatRenewal(renews) }),
          ]
            .filter(Boolean)
            .join(" · ")}
        </span>
      </div>
      <div className="plan-windows">
        {explanation && <p className="caption">{explanation}</p>}
        {!reconnecting &&
          windows.map((window) => (
            <PlanWindow
              key={window.Kind}
              account={Key}
              window={window}
              now={now}
            />
          ))}
      </div>
      <div className="account-state">
        <Badge tone={badge?.[1]}>{badge ? t(badge[0]) : Status}</Badge>
        {Details && (!reconnecting || unpriced > 0) && (
          <>
            {Status === AccountStatus.Unknown ? (
              <span className="caption">{t("accounts.notUsedYet")}</span>
            ) : used ? (
              <span className="caption tabular">
                {fee
                  ? t("accounts.usedOfPaid", {
                      used,
                      paid: formatMoney(Number(fee)),
                    })
                  : t("accounts.used", { used })}
              </span>
            ) : (
              <span className="caption">{t("accounts.noListPriceForThe")}</span>
            )}
            {Status !== AccountStatus.Unknown && unpriced > 0 && (
              <span className="caption">
                {plural("accounts.requestsWithoutListPrice", unpriced)}
              </span>
            )}
            {!reconnecting &&
              Status !== AccountStatus.Unknown &&
              IdleDays > 0 && (
                <span className="caption">
                  {plural("accounts.idleForDaysCount", IdleDays)}
                </span>
              )}
          </>
        )}
        {reconnecting && onReconnect && (
          <button
            type="button"
            aria-label={t("accounts.reconnect", { key: Key })}
            onClick={onReconnect}
          >
            {t("common.reconnect")}
          </button>
        )}
      </div>
    </li>
  );
}

function strategyLabel(strategy: PoolStrategy) {
  const label: MessageKey | undefined = strategyLabels[strategy];
  return label ? t(label) : strategy;
}

function ownerName(directory: Directory, id: string) {
  const user = directory.Users?.find((item) => item.ID === id);
  return user?.Email || user?.Name || t("accounts.anotherPerson");
}

export function AccountsPage({
  session,
  directory,
  permissions,
  data,
  open,
}: PageContext) {
  const overview = asRecord(data) as Partial<Overview>;
  const accounts = overview.Accounts ?? [];
  const pools = overview.Pools ?? [];
  // Names of services, and the order and state of pool members. The page stays
  // useful without them. Each reply applies on its own, so the pool order does
  // not wait for the service catalog.
  const [poolList, setPoolList] = useState<{
    rows: Pool[];
    errors: unknown[];
  }>();
  // Request-start order for pool reads. An Edit pool read must use the newest
  // confirmed page list only when that page read started after the edit read,
  // so an older pending page read cannot replace the edit's newer settings.
  // `pool.set` replaces the complete pool.
  const poolReadOrder = useRef(0);
  const latestPools = useRef<{ order: number; rows: Pool[] }>({
    order: 0,
    rows: [],
  });
  const [services, setServices] = useState<{
    providers: Values[];
    presets: Preset[];
    errors: unknown[];
    catalogLoaded: boolean;
  }>();
  const [editing, setEditing] = useState<string>();
  // `pool` marks the missing-pool notice, which a refresh can clear.
  // `catalog` marks the notice that Reconnect needs the service catalog.
  const [notice, setNotice] = useState<{
    message: string;
    pool?: string;
    catalog?: boolean;
  }>();
  // The dialog always submits to the workspace on the screen. A late answer
  // must not open the pool of a workspace that the person has left, or replace
  // a form that opened in the meantime.
  const pendingEdit = useRef<AbortController>(undefined);
  const noticeAlert = useRef<HTMLParagraphElement>(null);
  useEffect(() => () => pendingEdit.current?.abort(), []);
  // The accounts can push the notice far above the activated Edit pool button.
  // Focus and reveal it so the person sees why no editor opened.
  useLayoutEffect(() => {
    if (!notice) return;
    const target = noticeAlert.current;
    if (!target) return;
    target.focus({ preventScroll: true });
    target.scrollIntoView?.({ block: "nearest" });
  }, [notice]);
  function show(view: DialogView) {
    pendingEdit.current?.abort();
    open(view);
  }

  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    void Promise.allSettled(
      ["provider.list", "catalog.search"].map((action) =>
        execute(session, action, {}, signal),
      ),
    ).then((results) => {
      if (signal.aborted) return;
      const [providers, catalog] = results;
      if (catalog.status === "fulfilled")
        setNotice((current) => (current?.catalog ? undefined : current));
      // A failed refresh keeps the last answered list so a known subscription
      // service still reconnects through its catalog preset.
      setServices((previous) => ({
        providers:
          providers.status === "fulfilled"
            ? asArray<Values>(providers.value.data)
            : (previous?.providers ?? []),
        presets:
          catalog.status === "fulfilled"
            ? asArray<Preset>(catalog.value.data)
            : (previous?.presets ?? []),
        errors: results.flatMap((result) =>
          result.status === "rejected" ? [result.reason] : [],
        ),
        catalogLoaded:
          catalog.status === "fulfilled" || (previous?.catalogLoaded ?? false),
      }));
    });
    const pageRead = ++poolReadOrder.current;
    void execute(session, "pool.list", {}, signal).then(
      (result) => {
        if (signal.aborted) return;
        const rows = asArray<Pool>(result.data);
        latestPools.current = { order: pageRead, rows };
        setPoolList({ rows, errors: [] });
        // A refresh that lists the pool again makes the missing-pool notice
        // stale, because Edit pool can open the pool now.
        setNotice((current) => {
          if (!current?.pool) return current;
          const { pool } = current;
          return rows.some(
            (item) => item.Name === pool && item.Owner === directory.Actor,
          )
            ? undefined
            : current;
        });
      },
      (error) => {
        if (signal.aborted) return;
        setPoolList({ rows: [], errors: [error] });
      },
    );
    return () => controller.abort();
  }, [data]);

  // The response has details only for the accounts of the signed-in person.
  const own = accounts.filter((account) => account.Details);
  // Render again when a displayed deadline passes, so the next reset advances
  // and expired windows stay marked stale until the next refresh.
  const now = useRefreshAt(
    own.flatMap((account) => [
      deadline(account.Until),
      deadline(account.Details?.ExpiresAt),
      ...(account.Details?.Windows ?? []).map(({ ResetsAt }) =>
        deadline(ResetsAt),
      ),
    ]),
  );
  const canConnect = canOperate("account.connect", permissions);
  const outside = accounts.filter((account) => !account.Pools?.length);
  const reset = nextReset(own, now);
  const paid = usedVersusPaid(own);
  const partialFailure = [
    ...new Set(
      [...(services?.errors ?? []), ...(poolList?.errors ?? [])].map(friendly),
    ),
  ].join(" · ");

  function presetOf(account: Account) {
    const name = account.Providers?.[0];
    const base = services?.providers.find(
      (item) => item.Name === name,
    )?.BaseURL;
    const presets = services?.presets.filter((item) => item.Kind) ?? [];
    const preset =
      presets.find(
        (item) =>
          typeof base === "string" &&
          typeof item.BaseURL === "string" &&
          normalizedBaseURL(item.BaseURL) === normalizedBaseURL(base),
      ) ?? presets.find((item) => !base && item.ID === name);
    return preset && servicePreset(presets, preset);
  }

  function connect() {
    const names = pools
      .filter((pool) => pool.Owner === directory.Actor)
      .map((pool) => pool.Name);
    show({
      action: "account.connect",
      initial: {
        Pool: names[0] ?? "",
        Pools: JSON.stringify(names),
        Names: JSON.stringify(accounts.map((account) => account.Key)),
      },
    });
  }

  function reconnect(account: Account) {
    const preset = presetOf(account);
    if (!preset) {
      if (!services?.catalogLoaded) {
        // Without an answered catalog, the service kind is unknown. Ask for a
        // retry instead of offering a provider key to a subscription account.
        setNotice({
          message: t("accounts.someDetailsCouldNotBe"),
          catalog: true,
        });
        return;
      }
      // `account.connect` knows only catalog services.
      return show({
        action: "credential.set",
        credentialRotation: {
          provider: account.Providers?.[0] ?? "",
          name: account.Key,
        },
        initial: { OwnAccount: "true" },
      });
    }
    show({
      action: "account.connect",
      initial: {
        Title: t("accounts.reconnect", { key: account.Key }),
        Reconnect: account.Key,
        Service: preset.ID,
        ServiceName: preset.Name,
        Pool: account.Pools?.[0] ?? "",
      },
    });
  }

  // `pool.set` replaces the complete pool, so start from its current settings.
  async function edit(name: string) {
    if (pendingEdit.current) return;
    const controller = new AbortController();
    pendingEdit.current = controller;
    const { signal } = controller;
    setEditing(name);
    setNotice(undefined);
    const editRead = ++poolReadOrder.current;
    try {
      const result = await execute(session, "pool.list", {}, signal);
      if (signal.aborted) return;
      const rows =
        latestPools.current.order > editRead
          ? latestPools.current.rows
          : asArray<Pool>(result.data);
      const pool = rows.find(
        (item) => item.Name === name && item.Owner === directory.Actor,
      );
      if (pool)
        open({
          action: "pool.set",
          initial: {
            Title: t("accounts.editPool", { name }),
            Pool: JSON.stringify(pool),
            Names: JSON.stringify(own.map((account) => account.Key)),
          },
        });
      else
        setNotice({
          message: t("accounts.thisPoolNoLongerExists"),
          pool: name,
        });
    } catch (error) {
      if (!signal.aborted) setNotice({ message: friendly(error) });
    } finally {
      if (pendingEdit.current === controller) {
        pendingEdit.current = undefined;
        setEditing(undefined);
      }
    }
  }

  function rows(list: Account[], pool?: Pool) {
    return list.map((account) => (
      <AccountRow
        key={account.Key}
        account={account}
        peers={pool && list.filter((item) => item !== account)}
        service={presetOf(account)?.Name ?? account.Providers?.[0] ?? ""}
        owner={
          account.Details ? undefined : ownerName(directory, account.Owner)
        }
        reason={
          (
            pool ??
            poolList?.rows.find((item) =>
              item.Accounts?.some(({ Key }) => Key === account.Key),
            )
          )?.Accounts?.find(({ Key }) => Key === account.Key)?.Reason
        }
        now={now}
        onReconnect={
          canConnect && services && account.Details
            ? () => reconnect(account)
            : undefined
        }
      />
    ));
  }

  return (
    <>
      <div className="page-header">
        <div className="page-title-group">
          <h1 id="title" tabIndex={-1}>
            {t("common.accounts")}
          </h1>
          <p id="description">{t("accounts.poolYourOwnSubscriptionsAnd")}</p>
        </div>
        {canConnect && (
          <div className="page-primary-action">
            <button type="button" className="primary" onClick={connect}>
              {t("accounts.connectAccountNew")}
            </button>
          </div>
        )}
      </div>

      {notice && (
        <p ref={noticeAlert} className="notice" role="alert" tabIndex={-1}>
          {notice.message}
        </p>
      )}
      {partialFailure && (
        <p className="notice notice-warning" role="status">
          {t("accounts.someDetailsCouldNotBe")} {partialFailure}
        </p>
      )}

      {accounts.length === 0 && pools.length === 0 ? (
        <EmptyState
          title={t("accounts.noAccountsYet")}
          description={
            canConnect
              ? t("accounts.selectConnectAccountAboveTo")
              : t("accounts.youNeedThePermissionTo")
          }
        />
      ) : (
        <>
          <div className="kpi-grid">
            <KpiCard
              label={t("accounts.availableAccounts")}
              value={t("accounts.countOf", {
                count: own.filter(serves).length,
                total: own.length,
              })}
              caption={availability(own)}
            />
            <KpiCard
              label={t("accounts.nextReset")}
              value={reset ? formatWait(reset.at, now) : "—"}
              caption={reset?.label ?? t("accounts.noResetIsKnown")}
            />
            <KpiCard
              label={t("accounts.usedVsPaid")}
              value={paid.value}
              caption={paid.caption}
            />
          </div>

          {pools.map(({ Name, Owner, Strategy }) => {
            const pool = poolList?.rows.find((item) => item.Name === Name);
            const order = pool?.Members?.map((member) => member.Key);
            const members = accounts
              .filter((account) => account.Pools?.includes(Name))
              .sort((a, b) =>
                order ? order.indexOf(a.Key) - order.indexOf(b.Key) : 0,
              );
            // Only `pool.list` supplies the listed order. Until then, do not
            // label the pool with an order the page cannot confirm.
            const listed =
              Strategy !== PoolStrategy.Ordered || order !== undefined;
            return (
              <article className="entity-card account-card" key={Name}>
                <div className="entity-card-head">
                  <div className="row">
                    <h2 className="entity-name">{Name}</h2>
                    {listed && (
                      <Badge tone={BadgeTone.Accent}>
                        {strategyLabel(Strategy)}
                      </Badge>
                    )}
                    <Badge>{t("accounts.ownerOnly")}</Badge>
                  </div>
                  {Owner === directory.Actor &&
                    canOperate("pool.set", permissions) && (
                      <button
                        type="button"
                        aria-label={t("accounts.editPool", { name: Name })}
                        aria-disabled={editing === Name}
                        disabled={editing !== undefined && editing !== Name}
                        onClick={() => void edit(Name)}
                      >
                        {t("accounts.editPoolValue")}
                      </button>
                    )}
                </div>
                {members.length > 0 ? (
                  <ul
                    className="account-list"
                    aria-label={t("accounts.accountsOf", { name: Name })}
                  >
                    {rows(
                      members,
                      pool ?? { Name, Owner, Members: null, Accounts: null },
                    )}
                  </ul>
                ) : (
                  <p className="caption">
                    {t("accounts.thisPoolHasNoAccounts")}
                  </p>
                )}
              </article>
            );
          })}

          {outside.length > 0 && (
            <article className="entity-card account-card">
              <div className="entity-card-head">
                <div className="entity-card-title-block">
                  <h2 className="entity-name">{t("accounts.notInAPool")}</h2>
                  <p className="entity-sub">
                    {t("accounts.theseAccountsServeOnlyThe")}
                  </p>
                </div>
              </div>
              <ul
                className="account-list"
                aria-label={t("accounts.accountsWithoutAPool")}
              >
                {rows(outside)}
              </ul>
            </article>
          )}
        </>
      )}
    </>
  );
}
