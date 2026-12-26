// SPDX-License-Identifier: Apache-2.0
import { formatUSD } from "./format";
import { language, type MessageKey, t } from "./i18n";

// The parts of `account.usage`, `pool.list` and `catalog.search` that the
// Accounts page and its forms read.

export enum AccountStatus {
  Active = "active",
  Waiting = "waiting_for_reset",
  Reconnect = "reconnect_needed",
  Exhausted = "exhausted",
  Unknown = "unknown",
}

export enum WindowKind {
  FiveHour = "five_hour",
  Daily = "daily",
  Weekly = "weekly",
  Monthly = "monthly",
}

export enum UsageSource {
  Official = "official",
  Estimated = "estimated",
}

export enum PoolStrategy {
  ResetSoonest = "reset_soonest",
  Balanced = "balanced",
  Ordered = "ordered",
}

export const strategyLabels: Record<PoolStrategy, MessageKey> = {
  [PoolStrategy.ResetSoonest]: "accounts.strategyResetSoonest",
  [PoolStrategy.Balanced]: "accounts.strategyBalanced",
  [PoolStrategy.Ordered]: "accounts.strategyOrdered",
};

export const windowLabels: Record<WindowKind, MessageKey> = {
  [WindowKind.FiveHour]: "accounts.windowFiveHour",
  [WindowKind.Daily]: "accounts.windowDaily",
  [WindowKind.Weekly]: "accounts.windowWeekly",
  [WindowKind.Monthly]: "accounts.windowMonthly",
};

export interface UsageWindow {
  Kind: WindowKind;
  PercentUsed: number | null;
  ResetsAt: string | null;
  Source: UsageSource;
}

export interface Account {
  Key: string;
  Owner: string;
  Providers: string[] | null;
  Pools: string[] | null;
  Status: AccountStatus;
  Until: string | null;
  IdleDays: number;
  /** Null for the account of another person. */
  Details: {
    Windows: UsageWindow[] | null;
    FeeUSD: string | null;
    RenewsAt: string | null;
    ExpiresAt: string | null;
    ListValueUSD: string | null;
    UnpricedRequests: number;
  } | null;
}

export interface Overview {
  Accounts: Account[] | null;
  Pools: { Name: string; Owner: string; Strategy: PoolStrategy }[] | null;
}

export interface PoolMember {
  Key: string;
  Tier?: number;
}

export interface Pool {
  Name: string;
  Owner: string;
  Strategy?: PoolStrategy;
  Members: PoolMember[] | null;
  Models?: Record<string, string[]>;
  /** The state of each member. */
  Accounts: { Key: string; Reason?: string }[] | null;
}

export interface Preset {
  ID: string;
  Name: string;
  Kind?: "metered" | "subscription";
  Service?: string;
  BaseURL?: string;
  KeyURL?: string;
  Plans?: { Name: string; FeeUSD?: string }[];
  References?: Record<string, string> | null;
}

/** The preset that names a service. Several presets can accept the same key. */
export function servicePreset(presets: Preset[], preset: Preset): Preset {
  return presets.find((item) => item.ID === preset.Service) ?? preset;
}

/** One preset for each subscription that has a documented page for its key. */
export function subscriptions(presets: Preset[]): Preset[] {
  const plans = presets.filter(
    (item) => item.Kind === "subscription" && item.KeyURL,
  );
  return [...new Set(plans.map((item) => servicePreset(plans, item)))].sort(
    (a, b) => a.Name.localeCompare(b.Name),
  );
}

export function formatMoney(amount: number): string {
  const small = amount > 0 && amount < 0.01;
  return (
    (small ? "<" : "") +
    formatUSD(small ? 0.01 : amount, {
      maximumFractionDigits: 2,
      trailingZeroDisplay: "stripIfInteger",
    })
  );
}

/** The day of a billing cycle, which the gateway counts in UTC. */
export function formatRenewal(value: string): string {
  return new Date(value).toLocaleDateString(language(), {
    month: "short",
    day: "numeric",
    timeZone: "UTC",
  });
}

/** The time that remains, or the day when it is more than one day away. */
export function formatWait(value: string, now: number): string {
  const date = new Date(value);
  const minutes = Math.ceil((date.getTime() - now) / 60_000);
  if (minutes <= 0) return t("time.now");
  if (minutes < 60) return t("time.minutes", { minutes });
  if (minutes < 24 * 60)
    return t("time.hoursMinutes", {
      hours: Math.floor(minutes / 60),
      minutes: minutes % 60,
    });
  // The name of a day is ambiguous from the same weekday of the next week.
  if (minutes < 6 * 24 * 60)
    return date.toLocaleDateString(language(), { weekday: "short" });
  return date.toLocaleDateString(language(), {
    month: "short",
    day: "numeric",
  });
}

/** The whole percentage that remains. Zero only when nothing remains. */
export function percentLeft(used: number): number {
  return used >= 100 ? 0 : Math.max(1, Math.round(100 - used));
}
