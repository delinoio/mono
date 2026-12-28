// SPDX-License-Identifier: Apache-2.0
import { asArray, asRecord } from "./format";
import { execute, type Session, type Values } from "./operations";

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
  from: string;
  to: string;
  provider: string;
  groupBy: UsageDimension;
}

export interface UsageReport {
  query: UsageQuery;
  totals: Values;
  records: Values[];
}

export async function loadUsageReport(
  session: Session,
  query: UsageQuery,
  signal: AbortSignal,
): Promise<UsageReport> {
  const input: Values = {};
  if (query.from) input.From = new Date(query.from).toISOString();
  if (query.to) input.To = new Date(query.to).toISOString();
  if (query.provider) input.Provider = query.provider;
  const [report, ledger] = await Promise.all([
    execute(session, "usage.get", { ...input, GroupBy: query.groupBy }, signal),
    execute(session, "usage.list", input, signal),
  ]);
  return {
    query,
    totals: asRecord(report.data),
    records: asArray<Values>(ledger.data),
  };
}
