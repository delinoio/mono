// SPDX-License-Identifier: Apache-2.0
import { expect, test } from "@rstest/core";
import { captureInstallation } from "./installation.ts";

test("captures the GitHub handoff once without storing callback credentials", () => {
  sessionStorage.setItem("console.github.organization", "studio-id");
  const path = "/github/setup?installation_id=3&code=code&state=state";
  window.history.replaceState(null, "", path);
  expect(captureInstallation()).toEqual({
    organizationId: "studio-id",
    callback: { githubInstallationId: 3n, code: "code", state: "state" },
  });
  expect(window.location.search).toBe("");
  expect(sessionStorage.getItem("console.github.organization")).toBeNull();
  window.history.replaceState(null, "", path);
  expect(captureInstallation()).toBeUndefined();
  expect(window.location.search).toBe("");
});

test.each([
  ["a missing code", "installation_id=3&state=state"],
  ["an installation ID of zero", "installation_id=0&code=code&state=state"],
  [
    "an installation ID above the signed int64 limit",
    "installation_id=9223372036854775808&code=code&state=state",
  ],
] as const)(
  "keeps the initiating organization for a callback with %s",
  (_name, query) => {
    sessionStorage.setItem("console.github.organization", "studio-id");
    window.history.replaceState(null, "", `/github/setup?${query}`);
    expect(captureInstallation()).toEqual({
      organizationId: "studio-id",
      callback: undefined,
    });
    expect(window.location.search).toBe("");
    expect(sessionStorage.getItem("console.github.organization")).toBeNull();
  },
);
