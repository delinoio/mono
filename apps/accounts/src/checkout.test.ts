// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import { checkoutPage } from "./checkout.tsx";

describe("checkoutPage", () => {
  const url = "https://accounts.delino.io/checkout";

  test.each([
    ["ko", "ko"],
    ["pt-BR", "pt-BR"],
    ["zh-Hans", "zh-Hans"],
  ])("opens %s as %s", (locale, expected) => {
    expect(checkoutPage(url, locale)).toBe(`${url}?locale=${expected}`);
  });

  test("opens checkout on browsers without URL.parse", () => {
    const parse = Object.getOwnPropertyDescriptor(URL, "parse");
    Object.defineProperty(URL, "parse", {
      configurable: true,
      value: undefined,
    });
    try {
      expect(checkoutPage(`${url}?theme=dark`, "pt-BR")).toBe(
        `${url}?theme=dark&locale=pt-BR`,
      );
    } finally {
      if (parse === undefined) Reflect.deleteProperty(URL, "parse");
      else Object.defineProperty(URL, "parse", parse);
    }
  });

  test("keeps the query of the address", () => {
    expect(checkoutPage(`${url}?theme=dark`, "en")).toBe(
      `${url}?theme=dark&locale=en`,
    );
  });

  test.each([
    "",
    "txn_test",
    "http://accounts.delino.io/checkout",
    "javascript:alert(1)",
  ])("rejects %j without naming it", (address) => {
    expect(() => checkoutPage(address, "en")).toThrow(
      /^The checkout address is not valid$/,
    );
  });
});
