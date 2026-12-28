// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

describe("OwnSand billing unlink guidance", () => {
  for (const { locale, prefix, repeat, grace } of [
    {
      locale: "English",
      prefix: "",
      repeat:
        "less than 30 days after the last removal suspends the organization immediately",
      grace: "72 hours before suspension",
    },
    {
      locale: "Korean",
      prefix: "/ko",
      repeat: "이전 연결 해제 후 30일이 지나기 전에",
      grace: "72시간의 유예 기간",
    },
  ]) {
    test(`explains repeat and first unlink timing in ${locale}`, async ({
      app,
      screen,
    }) => {
      await app.open(`${prefix}/guide/accounts-billing/non-payment`);

      const rule = screen.getByText(repeat, { exact: false });
      await expect(rule).toBeVisible();
      await expect(rule).toContainText(grace);
    });
  }
});
