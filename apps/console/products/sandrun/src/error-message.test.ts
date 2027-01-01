// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, test } from "@rstest/core";
import en from "../i18n/messages/en.json";
import { errorMessage } from "./format.ts";
import { sourceLocalizer } from "./i18n.ts";

describe("errorMessage", () => {
  test("keeps the upstream explanation when the OwnSand device pool is unavailable", () => {
    expect(
      errorMessage(
        new ConnectError("OwnSand is unavailable; try again", Code.Unavailable),
        sourceLocalizer.t,
      ),
    ).toBe("OwnSand is unavailable; try again");
  });

  test("keeps other unavailable errors as the localized SandRun outage", () => {
    expect(
      errorMessage(
        new ConnectError(
          "could not refresh the access token",
          Code.Unavailable,
        ),
        sourceLocalizer.t,
      ),
    ).toBe(en["errors.unavailable"]);
  });
});
