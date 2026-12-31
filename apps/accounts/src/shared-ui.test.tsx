// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { afterEach, describe, expect, test } from "@rstest/core";
import { cleanup, render, screen } from "@testing-library/react";
import { Detail, Empty, Loading, PageHeader } from "./components/ui.tsx";
import { I18nProvider, loadInitialLanguage } from "./i18n.ts";

afterEach(cleanup);

describe("Shared delino-ui adoption in Accounts", () => {
  test("PageHeader, Empty, Loading, and Detail render shared delino-ui primitives", async () => {
    const initial = await loadInitialLanguage();
    const { container } = render(
      <I18nProvider initial={initial}>
        <PageHeader title="Billing" description="Manage accounts" />
        <Loading label="Loading accounts" />
        <Empty title="No accounts">Create one to start.</Empty>
        <dl className="details">
          <Detail term="Plan">Pro</Detail>
        </dl>
      </I18nProvider>,
    );

    expect(container.querySelector("header.dui-page-header")).toBeTruthy();
    expect(
      screen.getByRole("heading", { level: 1, name: "Billing" }),
    ).toBeTruthy();
    expect(container.querySelector(".dui-list-skeleton")).toBeTruthy();
    expect(container.querySelector(".dui-empty-state")).toBeTruthy();
    expect(container.querySelector(".dui-detail-item")).toBeTruthy();
  });

  test("index.css relies on delino-ui for [data-theme] color tokens", () => {
    const css = readFileSync(
      fileURLToPath(new URL("./index.css", import.meta.url)),
      "utf8",
    );
    expect(css).not.toContain(':root[data-theme="light"]');
    expect(css).not.toContain(':root[data-theme="dark"]');
  });

  test("index.css scopes color-scheme so it does not override delino-ui [data-theme]", () => {
    const css = readFileSync(
      fileURLToPath(new URL("./index.css", import.meta.url)),
      "utf8",
    );
    const stripped = css.replace(/\/\*[\s\S]*?\*\//g, "");
    const colorSchemeRules = [
      ...stripped.matchAll(/(?:^|[}\s])(:root[^{]*)\{([^}]*)\}/g),
    ]
      .filter(([, , body]) => /\bcolor-scheme\s*:/.test(body))
      .map(([, selector, body]) => ({
        selector: selector.trim(),
        body: body.trim(),
      }));

    expect(colorSchemeRules).toEqual([
      {
        selector: ":root:not([data-theme])",
        body: expect.stringMatching(/\bcolor-scheme:\s*light\s+dark\s*;/),
      },
    ]);
  });
});
