// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, expect, test } from "@rstest/core";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { cleanup, screen, waitFor, within } from "@testing-library/react";
import { LedgerEntryKind } from "@delino/accounts-protos/v1/credit_pb";
import de from "../i18n/messages/de.json";
import en from "../i18n/messages/en.json";
import ko from "../i18n/messages/ko.json";
import { formatUsd } from "./money.ts";
import { click, calls } from "./testing/billing-harness.ts";
import { ACCOUNT_ID, createFakeApi, OWNER } from "./testing/fake-api.ts";
import { renderAppWithI18n, settle } from "./testing/render.tsx";

const DEC31_BEFORE_MIDNIGHT = new Date("2025-12-31T23:59:59Z");
const EXPECTED_MOMENT = new Date("2025-12-31T23:59:59.999Z");
const LAST_MICROSECOND = 999_999_000;
const LAST_MILLISECOND = 999_000_000;
const ACCOUNT_PATH = `/billing/${ACCOUNT_ID}`;

const INVOICES = [
  {
    transaction: "txn_microsecond",
    amountUsdMicros: 1_000_000n,
    nanos: LAST_MICROSECOND,
  },
  {
    transaction: "txn_millisecond",
    amountUsdMicros: 2_000_000n,
    nanos: LAST_MILLISECOND,
  },
] as const;

const LEDGER = [
  {
    ledgerEntryId: "0193a1b2-0004-7000-8000-000000000001",
    amountUsdMicros: 1_000_000n,
    balanceAfterUsdMicros: 2_000_000n,
    nanos: LAST_MICROSECOND,
  },
  {
    ledgerEntryId: "0193a1b2-0004-7000-8000-000000000002",
    amountUsdMicros: 2_000_000n,
    balanceAfterUsdMicros: 4_000_000n,
    nanos: LAST_MILLISECOND,
  },
] as const;

const LANGUAGES = [
  { lang: "en", messages: en, option: "English" },
  { lang: "de", messages: de, option: "Deutsch" },
  { lang: "ko", messages: ko, option: "한국어" },
] as const;

/** The timestamp at December 31, 2025 23:59:59 with the given nanoseconds. */
function beforeMidnight(nanos: number) {
  return { ...timestampFromDate(DEC31_BEFORE_MIDNIGHT), nanos };
}

async function openSection(section: string, messages: typeof en) {
  const nav = await screen.findByRole("navigation", {
    name: messages["billingAccount.sections"],
  });
  await click(await within(nav).findByRole("link", { name: section }));
}

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  document.documentElement.lang = "en";
});

test("keeps invoice dates and ledger times on December 31 just before midnight", async () => {
  const api = createFakeApi();
  api.userId = OWNER;
  const account = api.accounts.get(ACCOUNT_ID)!;
  account.linked = [];
  account.usage = [];
  account.invoices = INVOICES.map((invoice) => ({
    paddleTransactionId: invoice.transaction,
    kind: LedgerEntryKind.MANUAL_TOP_UP,
    amountUsdMicros: invoice.amountUsdMicros,
    createTime: beforeMidnight(invoice.nanos),
  }));
  account.ledger = LEDGER.map((entry) => ({
    ledgerEntryId: entry.ledgerEntryId,
    billingAccountId: ACCOUNT_ID,
    kind: LedgerEntryKind.MANUAL_TOP_UP,
    amountUsdMicros: entry.amountUsdMicros,
    balanceAfterUsdMicros: entry.balanceAfterUsdMicros,
    createTime: beforeMidnight(entry.nanos),
    paddleTransactionId: "",
    creditGrantId: "",
    service: "",
    organizationId: "",
    meter: "",
    quantity: 0n,
  }));

  await renderAppWithI18n(ACCOUNT_PATH, { api });
  await screen.findByRole("heading", { name: "Acme Robotics", level: 1 });
  await settle();

  let comboboxName = en["common.language"];
  for (const [index, language] of LANGUAGES.entries()) {
    if (index > 0) {
      await click(screen.getByRole("combobox", { name: comboboxName }));
      await click(await screen.findByRole("option", { name: language.option }));
      await waitFor(() =>
        expect(
          screen.getByRole("combobox", {
            name: language.messages["common.language"],
          }),
        ).toBeTruthy(),
      );
    }
    comboboxName = language.messages["common.language"];

    await openSection(
      language.messages["billingAccount.tab.invoices"],
      language.messages,
    );
    const invoiceList = await screen.findByRole("list", {
      name: language.messages["invoices.title"],
    });
    const invoiceRows = within(invoiceList).getAllByRole("listitem");
    expect(invoiceRows).toHaveLength(INVOICES.length);
    const expectedDay = EXPECTED_MOMENT.toLocaleDateString(language.lang, {
      dateStyle: "medium",
    });
    for (const invoice of INVOICES) {
      const row = invoiceRows.find((item) =>
        item.textContent?.includes(invoice.transaction),
      );
      expect(row).toBeTruthy();
      expect(row!.textContent).toContain(expectedDay);
      const openLabel = language.messages["invoices.openLabel"]
        .replace("{date}", expectedDay)
        .replace("{amount}", formatUsd(invoice.amountUsdMicros, language.lang))
        .replace("{transaction}", invoice.transaction);
      expect(
        within(row!).getByRole("button", { name: openLabel }),
      ).toBeTruthy();
    }

    await openSection(
      language.messages["billingAccount.tab.usage"],
      language.messages,
    );
    const ledgerList = await screen.findByRole("list", {
      name: language.messages["ledger.list"],
    });
    const ledgerRows = within(ledgerList).getAllByRole("listitem");
    expect(ledgerRows).toHaveLength(LEDGER.length);
    const expectedTime = `${EXPECTED_MOMENT.toLocaleString(language.lang, {
      dateStyle: "medium",
      timeStyle: "short",
    })} UTC`;
    for (const row of ledgerRows) {
      expect(row.textContent).toContain(expectedTime);
    }
  }

  expect(calls(api, "GetInvoiceUrl")).toHaveLength(0);
});
