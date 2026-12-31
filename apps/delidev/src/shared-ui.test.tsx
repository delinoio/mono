// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { afterEach, describe, expect, test } from "@rstest/core";
import { cleanup, render, screen } from "@testing-library/react";
import { Facts, NavIcon, NavSection, SectionCard } from "./ui/screen.tsx";

afterEach(cleanup);

describe("Shared delino-ui adoption in DeliDev", () => {
  test("SectionCard, Facts, and NavIcon use shared delino-ui primitives", () => {
    const { container } = render(
      <>
        <SectionCard title="Runners" count={3}>
          <Facts
            items={[
              ["Region", "us-east-1"],
              ["Status", "Online"],
            ]}
          />
        </SectionCard>
        <NavIcon id={NavSection.Settings} />
      </>,
    );

    expect(container.querySelector("section.dui-card.section")).toBeTruthy();
    expect(
      container.querySelector(".dui-card-header.section-header"),
    ).toBeTruthy();
    expect(
      screen.getByRole("heading", { level: 2, name: "Runners" }),
    ).toBeTruthy();
    expect(container.querySelector("dl.dui-detail-list.details")).toBeTruthy();
    expect(container.querySelectorAll(".dui-detail-item.detail")).toHaveLength(
      2,
    );
    expect(container.querySelector("svg.dui-icon.nav-icon")).toBeTruthy();
  });

  test("index.css relies on delino-ui for [data-theme] --dui-color tokens", () => {
    const css = readFileSync(
      fileURLToPath(new URL("./index.css", import.meta.url)),
      "utf8",
    );
    expect(css).not.toContain("--dui-color-surface:");
    expect(css).not.toContain(':root[data-theme="light"]');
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
