// SPDX-License-Identifier: Apache-2.0
import { describe, test } from "@e2e-dev/web";
import { expect } from "e2e";

describe("Gateway alias troubleshooting", () => {
  for (const { locale, prefix, missingDefault, wrongAlias } of [
    {
      locale: "English",
      prefix: "",
      missingDefault: "in a workspace without a default alias",
      wrongAlias: "The alias name is incorrect.",
    },
    {
      locale: "Korean",
      prefix: "/ko",
      missingDefault: "기본 별칭이 없는 워크스페이스",
      wrongAlias: "별칭 이름이 잘못되었습니다.",
    },
  ]) {
    test(`distinguishes missing and unknown aliases in ${locale}`, async ({
      app,
      screen,
    }) => {
      await app.open(`${prefix}/guide/gateway/troubleshooting`);

      await expect(
        screen.getByText(missingDefault, { exact: false }),
      ).toBeVisible();
      await expect(
        screen.getByRole("cell", { name: wrongAlias, exact: true }),
      ).toBeVisible();
    });
  }
});
