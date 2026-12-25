// SPDX-License-Identifier: Apache-2.0
import { useEffect, useRef, useState } from "react";
import {
  type Account,
  AccountStatus,
  formatMoney,
  formatRenewal,
  formatWait,
  type Overview,
  percentLeft,
  type Pool,
  type Preset,
  servicePreset,
  strategyLabels,
  UsageSource,
  type UsageWindow,
  WindowKind,
  windowLabels,
} from "../accounts";
import { asArray, asRecord, BadgeTone } from "../format";
import {
  canOperate,
  execute,
  friendly,
  type Directory,
  type Values,
} from "../operations";
import { Badge, EmptyState, KpiCard } from "../ui";
import type { DialogView } from "../dialog";
import type { PageContext } from "./types";

const statusBadges: Record<AccountStatus, [label: string, tone: BadgeTone]> = {
  [AccountStatus.Active]: ["Active", BadgeTone.Success],
  [AccountStatus.Waiting]: ["Waiting for reset", BadgeTone.Warning],
  [AccountStatus.Reconnect]: ["Reconnect needed", BadgeTone.Danger],
  [AccountStatus.Exhausted]: ["Exhausted", BadgeTone.Danger],
  [AccountStatus.Unknown]: ["Unknown", BadgeTone.Neutral],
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
    waiting && `${waiting} ${waiting === 1 ? "waits" : "wait"} for a reset`,
    exhausted && `${exhausted} exhausted`,
    rejected && `${rejected} ${rejected === 1 ? "needs" : "need"} to reconnect`,
  ].filter(Boolean);
  if (accounts.length === 0) return "You have no connected accounts";
  return reasons.join(" · ") || "All of them can serve requests";
}

/** The soonest recovery of an account or reset of a window with allowance. */
function nextReset(accounts: Account[]) {
  const resets: { at: string; label: string }[] = [];
  for (const account of accounts) {
    const windows = account.Details?.Windows ?? [];
    if (account.Status === AccountStatus.Waiting && account.Until) {
      const at = account.Until;
      const window = windows.find(
        ({ ResetsAt }) => ResetsAt && Date.parse(ResetsAt) === Date.parse(at),
      );
      const label = window
        ? `${windowLabels[window.Kind]} window`
        : "provider limit";
      resets.push({ at, label: `${account.Key} · ${label}` });
    } else if (serves(account)) {
      for (const { Kind, PercentUsed, ResetsAt } of windows) {
        if (ResetsAt && (PercentUsed ?? 0) < 100)
          resets.push({
            at: ResetsAt,
            label: `${account.Key} · ${windowLabels[Kind]} window`,
          });
      }
    }
  }
  return resets.sort((a, b) => Date.parse(a.at) - Date.parse(b.at)).at(0);
}

function usedVersusPaid(accounts: Account[]) {
  const compared = accounts.flatMap(({ Details }) =>
    Details?.ListValueUSD && Number(Details.FeeUSD) > 0 ? [Details] : [],
  );
  if (compared.length === 0)
    return { value: "—", caption: "No account has a known fee and list value" };
  const used = compared.reduce((sum, d) => sum + Number(d.ListValueUSD), 0);
  const paid = compared.reduce((sum, d) => sum + Number(d.FeeUSD), 0);
  const period = compared.some((details) => details.RenewsAt)
    ? "this cycle"
    : "in the last 30 days";
  const missing = accounts.length - compared.length;
  return {
    value: `${formatMoney(used)} / ${formatMoney(paid)}`,
    caption:
      `${(used / paid).toFixed(1)}× at list price ${period}` +
      (missing ? ` · ${missing} without a known fee or value` : ""),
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
  const label = windowLabels[window.Kind] ?? window.Kind;
  const left =
    used == null
      ? "Use unknown"
      : `${estimated ? "~" : ""}${percentLeft(used)}% left`;
  return (
    <div className="plan-window">
      <div className="plan-window-head">
        <span className="row">
          {label}
          {estimated && <Badge>Estimated</Badge>}
        </span>
        <span className="tabular">
          {left}
          {ResetsAt && ` · resets ${formatWait(ResetsAt, now)}`}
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
          aria-label={`${label} window of ${account}`}
          aria-valuetext={
            `${estimated ? "About " : ""}${100 - percentLeft(used)}% used, ` +
            `${percentLeft(used)}% left`
          }
        />
      )}
    </div>
  );
}

/** Why an account needs its person. The reason comes from `pool.list`. */
function reconnectReason(account: Account, reason = "", now: number) {
  const expires = account.Details?.ExpiresAt;
  if (expires && Date.parse(expires) <= now) return "This key expired.";
  switch (reason) {
    case "account_owner_unavailable":
      return "Confirm again that this is your account, or ask for access to this workspace.";
    case "credential_unavailable":
      return "The gateway could not read this key.";
  }
  return "The provider rejected this key.";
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
  const [label, tone] = statusBadges[Status] ?? [Status, BadgeTone.Neutral];
  const windows = [...(Details?.Windows ?? [])].sort(
    (a, b) => windowOrder.indexOf(a.Kind) - windowOrder.indexOf(b.Kind),
  );
  const renews = Details?.RenewsAt;
  const used = Details?.ListValueUSD;
  const fee = Details?.FeeUSD;

  let explanation = "";
  if (!Details) explanation = "Only the owner sees the plan and the usage.";
  else if (Status === AccountStatus.Reconnect) {
    explanation = reconnectReason(account, reason, now);
    if (peers)
      explanation += peers.some(serves)
        ? " Requests use the other accounts."
        : " No other account of this pool can serve requests now.";
  } else if (Status === AccountStatus.Exhausted)
    explanation = `The plan has no allowance left.${Until ? ` Next try: ${formatWait(Until, now)}.` : ""}`;
  else if (windows.length === 0)
    explanation =
      Status === AccountStatus.Waiting && Until
        ? `The provider limits this account. Next try: ${formatWait(Until, now)}.`
        : "No usage window is known yet.";

  return (
    <li className="account-row">
      <div className="cell-stack">
        <h3 className="entity-name">{Key}</h3>
        <span className="caption">
          {[service, owner, renews && `renews ${formatRenewal(renews)}`]
            .filter(Boolean)
            .join(" · ")}
        </span>
      </div>
      <div className="plan-windows">
        {explanation && <p className="caption">{explanation}</p>}
        {Status !== AccountStatus.Reconnect &&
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
        <Badge tone={tone}>{label}</Badge>
        {Details && Status !== AccountStatus.Reconnect && (
          <>
            {Status === AccountStatus.Unknown ? (
              <span className="caption">Not used yet</span>
            ) : used ? (
              <span className="caption tabular">
                {formatMoney(Number(used))} used
                {fee && ` of ${formatMoney(Number(fee))} paid`}
              </span>
            ) : (
              <span className="caption">No list price for the use</span>
            )}
            {Status !== AccountStatus.Unknown && IdleDays > 0 && (
              <span className="caption">
                Idle for {IdleDays} day{IdleDays === 1 ? "" : "s"}
              </span>
            )}
          </>
        )}
        {Status === AccountStatus.Reconnect && onReconnect && (
          <button
            type="button"
            aria-label={`Reconnect ${Key}`}
            onClick={onReconnect}
          >
            Reconnect
          </button>
        )}
      </div>
    </li>
  );
}

function ownerName(directory: Directory, id: string) {
  const user = directory.Users?.find((item) => item.ID === id);
  return user?.Email || user?.Name || "another person";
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
  // useful without them.
  const [extras, setExtras] = useState<{
    pools: Pool[];
    providers: Values[];
    presets: Preset[];
    failed: boolean;
  }>();
  const [editing, setEditing] = useState(false);
  const [editError, setEditError] = useState("");
  // The dialog always submits to the workspace on the screen. A late answer
  // must not open the pool of a workspace that the person has left, or replace
  // a form that opened in the meantime.
  const pendingEdit = useRef<AbortController>(undefined);
  useEffect(() => () => pendingEdit.current?.abort(), []);
  function show(view: DialogView) {
    pendingEdit.current?.abort();
    open(view);
  }

  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    void Promise.allSettled(
      ["pool.list", "provider.list", "catalog.search"].map((action) =>
        execute(session, action, {}, signal),
      ),
    ).then((results) => {
      if (signal.aborted) return;
      const [poolRows, providers, presets] = results.map((result) =>
        result.status === "fulfilled" ? result.value.data : [],
      );
      setExtras({
        pools: asArray<Pool>(poolRows),
        providers: asArray<Values>(providers),
        presets: asArray<Preset>(presets),
        failed: results.some((result) => result.status === "rejected"),
      });
    });
    return () => controller.abort();
  }, [data]);

  const now = Date.now();
  // The response has details only for the accounts of the signed-in person.
  const own = accounts.filter((account) => account.Details);
  const canConnect = canOperate("account.connect", permissions);
  const outside = accounts.filter((account) => !account.Pools?.length);
  const reset = nextReset(own);
  const paid = usedVersusPaid(own);

  function presetOf(account: Account) {
    const name = account.Providers?.[0];
    const base = extras?.providers.find((item) => item.Name === name)?.BaseURL;
    const presets = extras?.presets.filter((item) => item.Kind) ?? [];
    const preset =
      presets.find((item) => base && item.BaseURL === base) ??
      presets.find((item) => !base && item.ID === name);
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
    if (!preset)
      // `account.connect` knows only catalog services.
      return show({
        action: "credential.set",
        initial: {
          Provider: account.Providers?.[0] ?? "",
          Name: account.Key,
          OwnAccount: "true",
        },
      });
    show({
      action: "account.connect",
      initial: {
        Title: `Reconnect ${account.Key}`,
        Reconnect: account.Key,
        Service: preset.ID,
        ServiceName: preset.Name,
        Pool: account.Pools?.[0] ?? "",
      },
    });
  }

  // `pool.set` replaces the complete pool, so start from its current settings.
  async function edit(name: string) {
    const { signal } = (pendingEdit.current = new AbortController());
    setEditing(true);
    setEditError("");
    try {
      const result = await execute(session, "pool.list", {}, signal);
      if (signal.aborted) return;
      const pool = asArray<Pool>(result.data).find(
        (item) => item.Name === name && item.Owner === directory.Actor,
      );
      if (pool)
        open({
          action: "pool.set",
          initial: {
            Title: `Edit pool ${name}`,
            Pool: JSON.stringify(pool),
            Names: JSON.stringify(own.map((account) => account.Key)),
          },
        });
      else setEditError("This pool no longer exists. Refresh the page.");
    } catch (error) {
      if (!signal.aborted) setEditError(friendly(error));
    } finally {
      setEditing(false);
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
            extras?.pools.find((item) =>
              item.Accounts?.some(({ Key }) => Key === account.Key),
            )
          )?.Accounts?.find(({ Key }) => Key === account.Key)?.Reason
        }
        now={now}
        onReconnect={
          canConnect && extras && account.Details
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
            Accounts
          </h1>
          <p id="description">
            Pool your own subscriptions and see what is left in each one.
          </p>
        </div>
        {canConnect && (
          <div className="page-primary-action">
            <button type="button" className="primary" onClick={connect}>
              + Connect account
            </button>
          </div>
        )}
      </div>

      {editError && (
        <p className="notice" role="alert">
          {editError}
        </p>
      )}
      {extras?.failed && (
        <p className="notice notice-warning" role="status">
          Some details could not be loaded. Refresh to try again.
        </p>
      )}

      {accounts.length === 0 && pools.length === 0 ? (
        <EmptyState
          title="No accounts yet"
          description={
            canConnect
              ? "Select “Connect account” above to add your first subscription. Only your own virtual keys can use it."
              : "You need the permission to manage keys before you can connect an account. Ask a workspace owner."
          }
        />
      ) : (
        <>
          <div className="kpi-grid">
            <KpiCard
              label="Available accounts"
              value={`${own.filter(serves).length} of ${own.length}`}
              caption={availability(own)}
            />
            <KpiCard
              label="Next reset"
              value={reset ? formatWait(reset.at, now) : "—"}
              caption={reset?.label ?? "No reset is known"}
            />
            <KpiCard
              label="Used vs. paid"
              value={paid.value}
              caption={paid.caption}
            />
          </div>

          {pools.map(({ Name, Owner, Strategy }) => {
            const pool = extras?.pools.find((item) => item.Name === Name);
            const order = pool?.Members?.map((member) => member.Key) ?? [];
            const members = accounts
              .filter((account) => account.Pools?.includes(Name))
              .sort((a, b) => order.indexOf(a.Key) - order.indexOf(b.Key));
            return (
              <article className="entity-card account-card" key={Name}>
                <div className="entity-card-head">
                  <div className="row">
                    <h2 className="entity-name">{Name}</h2>
                    <Badge tone={BadgeTone.Accent}>
                      {strategyLabels[Strategy] ?? Strategy}
                    </Badge>
                    <Badge>Owner only</Badge>
                  </div>
                  {Owner === directory.Actor &&
                    canOperate("pool.set", permissions) && (
                      <button
                        type="button"
                        aria-label={`Edit pool ${Name}`}
                        disabled={editing}
                        onClick={() => void edit(Name)}
                      >
                        Edit pool
                      </button>
                    )}
                </div>
                {members.length > 0 ? (
                  <ul
                    className="account-list"
                    aria-label={`Accounts of ${Name}`}
                  >
                    {rows(
                      members,
                      pool ?? { Name, Owner, Members: null, Accounts: null },
                    )}
                  </ul>
                ) : (
                  <p className="caption">
                    This pool has no accounts, so its routes serve no requests.
                  </p>
                )}
              </article>
            );
          })}

          {outside.length > 0 && (
            <article className="entity-card account-card">
              <div className="entity-card-head">
                <div className="entity-card-title-block">
                  <h2 className="entity-name">Not in a pool</h2>
                  <p className="entity-sub">
                    These accounts serve only the routes that name them.
                  </p>
                </div>
              </div>
              <ul className="account-list" aria-label="Accounts without a pool">
                {rows(outside)}
              </ul>
            </article>
          )}
        </>
      )}
    </>
  );
}
