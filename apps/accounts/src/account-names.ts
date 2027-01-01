// SPDX-License-Identifier: Apache-2.0

/** A name as a reader sees it: one Unicode spelling and single spaces. */
export function visibleName(name: string): string {
  return name.normalize("NFC").replace(/\s+/g, " ").trim();
}

/**
 * The IDs of the accounts whose name looks the same as the name of another
 * account in the list, so a row needs its ID to be told apart.
 */
export function sharedNameAccountIds(
  accounts: readonly { billingAccountId: string; name: string }[],
): ReadonlySet<string> {
  const counts = new Map<string, number>();
  for (const account of accounts) {
    const name = visibleName(account.name);
    counts.set(name, (counts.get(name) ?? 0) + 1);
  }
  return new Set(
    accounts
      .filter((account) => (counts.get(visibleName(account.name)) ?? 0) > 1)
      .map((account) => account.billingAccountId),
  );
}
