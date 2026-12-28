// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import { checkoutPage } from "./checkout.tsx";

describe("checkoutPage", () => {
  const url = "https://polar.sh/checkout/polar_c_1";

  test.each([
    ["ko", "ko"],
    ["pt-BR", "pt"],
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
        `${url}?theme=dark&locale=pt`,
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

  test.each(["", "polar_c_1", "http://polar.sh/c", "javascript:alert(1)"])(
    "rejects %j without naming it",
    (address) => {
      expect(() => checkoutPage(address, "en")).toThrow(
        /^The checkout address is not valid$/,
      );
    },
  );
});
