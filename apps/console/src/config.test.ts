// SPDX-License-Identifier: Apache-2.0
import { expect, test } from "@rstest/core";
import { readConfig, resource, sandflowResource } from "./config.ts";

test("requests a separate SandFlow audience even with a local Accounts API", () => {
  const config = readConfig({
    PUBLIC_API_ORIGIN: "http://localhost:8080",
    PUBLIC_LOGTO_ENDPOINT: "https://identity.example.org",
    PUBLIC_LOGTO_APP_ID: "console",
  });
  expect(config.logto?.resources).toContain(resource);
  for (const product of ["ownsand", "sandrun"]) {
    expect(config.logto?.resources).toContain(
      "https://" + product + ".api.delino.io",
    );
    expect(config.logto?.scopes).toContain(product + ":use");
  }
  expect(config.logto?.resources).toContain(sandflowResource);
  expect(config.logto?.scopes).toContain("sandflow:use");
  expect(config.logto?.resources).not.toContain(config.apiOrigin);
});

test.each(["PUBLIC_API_ORIGIN", "PUBLIC_LOGTO_ENDPOINT"])(
  "rejects a %s that is neither HTTPS nor loopback",
  (name) => {
    expect(() =>
      readConfig({
        PUBLIC_LOGTO_ENDPOINT: "https://identity.example.org",
        PUBLIC_LOGTO_APP_ID: "console",
        [name]: "http://unsecured.example.org",
      }),
    ).toThrow("Configure an HTTPS origin or a loopback address");
  },
);
