// SPDX-License-Identifier: Apache-2.0
import { asArray, asRecord } from "./format";
import {
  ManagementError,
  execute,
  friendly,
  type Session,
  type Values,
} from "./operations";

export const usageDimensions = {
  model: "Model",
  provider: "Provider",
  alias: "Alias",
  key: "Key",
  account: "Account",
  customer: "Customer",
  run: "Run",
} as const;

export type UsageDimension = keyof typeof usageDimensions;

export interface UsageQuery {
  /** The submitted UTC instant of the From bound, or empty when unset. */
  from: string;
  /** The submitted UTC instant of the Until bound, or empty when unset. */
  to: string;
  provider: string;
  groupBy: UsageDimension;
}

export interface UsageReport {
  query: UsageQuery;
  totals: Values;
  records: Values[];
}

// An expired session ends every request, and a failure that names a field
// explains how to fix the filter. The read order breaks ties, so the shown
// text does not depend on which reply arrives first.
function failureRank(error: unknown) {
  if (!(error instanceof ManagementError)) return 4;
  if (error.code === "unauthenticated") return 0;
  if (error.field) return 1;
  if (error.code === "invalid_argument") return 2;
  return 3;
}

// The Usage page reads its report and ledger together. Show both failures
// when both reads fail, so a generic list failure cannot hide the field
// explanation from usage.get, and the report failure cannot hide the list
// failure's request ID.
function combineReadFailures(
  reportFailure: unknown,
  ledgerFailure: unknown,
): ManagementError {
  const failures = [
    { error: reportFailure, read: 0 },
    { error: ledgerFailure, read: 1 },
  ].sort(
    (a, b) => failureRank(a.error) - failureRank(b.error) || a.read - b.read,
  );
  const text = [...new Set(failures.map(({ error }) => friendly(error)))].join(
    " · ",
  );
  const primary = failures
    .map(({ error }) => error)
    .find(
      (error): error is ManagementError => error instanceof ManagementError,
    );
  return new ManagementError(
    primary?.code ?? "failed",
    { text },
    undefined,
    primary?.field,
  );
}

export async function loadUsageReport(
  session: Session,
  query: UsageQuery,
  signal: AbortSignal,
): Promise<UsageReport> {
  const input: Values = {};
  // Keep the submitted instants so a browser time zone change while the page
  // is open cannot move a repeated or refined query to another time range.
  if (query.from) input.From = query.from;
  if (query.to) input.To = query.to;
  if (query.provider) input.Provider = query.provider;
  const [report, ledger] = await Promise.allSettled([
    execute(session, "usage.get", { ...input, GroupBy: query.groupBy }, signal),
    execute(session, "usage.list", input, signal),
  ]);
  if (report.status === "rejected" && ledger.status === "rejected") {
    throw combineReadFailures(report.reason, ledger.reason);
  }
  if (report.status === "rejected") throw report.reason;
  if (ledger.status === "rejected") throw ledger.reason;
  return {
    query,
    totals: asRecord(report.value.data),
    records: asArray<Values>(ledger.value.data),
  };
}
