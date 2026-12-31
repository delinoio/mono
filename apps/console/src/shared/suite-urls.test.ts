// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, test } from "@rstest/core";
import {
  ACCOUNTS_URL,
  OWNSAND_CONSOLE_URL,
  SANDRUN_CONSOLE_URL,
  suiteAppUrls,
} from "./suite-urls.ts";

const original = window.location.href;

afterEach(() => {
  window.location.href = original;
});

describe("suiteAppUrls", () => {
  test("uses production URLs outside .delino.localhost", () => {
    window.location.href = "https://console.delino.io/";
    expect(suiteAppUrls()).toEqual({
      accounts: ACCOUNTS_URL,
      ownsand: OWNSAND_CONSOLE_URL,
      sandrun: SANDRUN_CONSOLE_URL,
      sandcrew: "https://console.delino.io/products/sandcrew",
    });
  });

  test("uses local URLs on a .delino.localhost console", () => {
    window.location.href = "https://console.delino.localhost/";
    expect(suiteAppUrls()).toEqual({
      accounts: "https://accounts.delino.localhost/",
      ownsand: "https://console.delino.localhost/products/ownsand",
      sandrun: "https://console.delino.localhost/products/sandrun",
      sandcrew: "https://console.delino.localhost/products/sandcrew",
    });
  });
});
