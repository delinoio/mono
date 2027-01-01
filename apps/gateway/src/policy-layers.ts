// SPDX-License-Identifier: Apache-2.0
import { asArray, asRecord } from "./format";

export function limitsConfigured(value: unknown): boolean {
  const limits = asRecord(value);
  return (
    ["RPM", "TPM", "Concurrency", "Requests", "Tokens", "Budget"].some(
      (field) => {
        const limit = limits[field];
        return (
          (typeof limit === "number" && Number.isFinite(limit) && limit > 0) ||
          (typeof limit === "bigint" && limit > 0n)
        );
      },
    ) || asArray(limits.Windows).length > 0
  );
}

// A positive limit, budget window, access restriction or guardrail marks a
// policy layer as configured. An explicitly empty allowlist still restricts
// access.
export function policyConfigured(value: unknown): boolean {
  const policy = asRecord(value);
  const access = asRecord(policy.Access);
  const guard = asRecord(policy.Guard);
  return (
    limitsConfigured(policy.Limits) ||
    // An explicitly empty allowlist still restricts access.
    ["Providers", "Models", "Regions", "CIDRs"].some((field) =>
      Array.isArray(access[field]),
    ) ||
    typeof access.MaxRetentionDays === "number" ||
    typeof access.MaxRetentionDays === "bigint" ||
    access.LocalOnly === true ||
    Array.isArray(guard.AllowNames) ||
    Array.isArray(guard.AllowTypes) ||
    ["Rules", "DenyNames", "DenyTypes"].some(
      (field) => asArray(guard[field]).length > 0,
    )
  );
}

// A layer contributes to the effective policy when it sets a limit, budget
// window, access restriction, guardrail, priority class or customer trust.
export function policyLayerActive(value: unknown): boolean {
  const policy = asRecord(value);
  return (
    policyConfigured(policy) ||
    asArray(policy.Priorities).length > 0 ||
    policy.TrustedCustomer === true
  );
}
