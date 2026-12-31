// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, test } from "@rstest/core";
import { cleanup, screen } from "@testing-library/react";
import korean from "../i18n/messages/ko.json";
import { I18nProvider } from "./i18n.ts";
import { MOCK_IDS } from "./mock/mock-api.ts";
import { renderConsole } from "./test-support.tsx";

afterEach(() => {
  cleanup();
  window.localStorage.clear();
  document.documentElement.lang = "en";
});

test("sets the document title to the active section and product", async () => {
  document.title = "Delino Console";
  renderConsole(`/orgs/${MOCK_IDS.acme}/devices`);
  await screen.findByRole("heading", { level: 1, name: "Devices" });
  expect(document.title).toBe("Devices · OwnSand");
});

test("localizes the document title", async () => {
  document.title = "Delino Console";
  renderConsole(`/orgs/${MOCK_IDS.acme}/devices`, {
    wrap: (console) => (
      <I18nProvider initial={{ lang: "ko", messages: korean }}>
        {console}
      </I18nProvider>
    ),
  });
  await screen.findByRole("heading", {
    level: 1,
    name: korean["devices.title"],
  });
  expect(document.title).toBe(`${korean["devices.title"]} · OwnSand`);
});
