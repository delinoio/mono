// SPDX-License-Identifier: Apache-2.0

type BillingAccountName = { billingAccountId: string; name: string };

const VISIBLE_NAME_CHARACTER =
  /[^\p{White_Space}\p{Default_Ignorable_Code_Point}\p{Cc}]/u;

/** Use the ID when the name has no visible text. */
export function billingAccountLabel(account: BillingAccountName): string {
  return VISIBLE_NAME_CHARACTER.test(account.name)
    ? account.name
    : account.billingAccountId;
}

/** A name as a reader sees it: one Unicode spelling and single spaces. */
export function visibleName(name: string): string {
  return name.normalize("NFC").replace(/\s+/g, " ").trim();
}

/**
 * The IDs of accounts that need a secondary label to distinguish them from
 * another account. A row that uses the ID as its primary label needs no second ID.
 */
export function sharedNameAccountIds(
  accounts: readonly BillingAccountName[],
): ReadonlySet<string> {
  const labels = accounts.map((account) => ({
    account,
    normalizedLabel: visibleName(billingAccountLabel(account)),
  }));
  const counts = new Map<string, number>();
  for (const { normalizedLabel } of labels) {
    counts.set(normalizedLabel, (counts.get(normalizedLabel) ?? 0) + 1);
  }
  return new Set(
    labels
      .filter(
        ({ account, normalizedLabel }) =>
          (counts.get(normalizedLabel) ?? 0) > 1 &&
          VISIBLE_NAME_CHARACTER.test(account.name),
      )
      .map(({ account }) => account.billingAccountId),
  );
}
