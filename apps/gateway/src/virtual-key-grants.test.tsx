// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, test } from "@rstest/core";
import { cleanup, render, screen, within } from "@testing-library/react";
import type { Values } from "./operations";
import { VirtualKeysPage } from "./pages/access-policy";

afterEach(cleanup);

// The Grants cell of each row, keyed by the key name, as visible text.
function grantCells(keys: Values[]) {
  render(
    <VirtualKeysPage
      page="Virtual keys"
      session={{ ID: "local" }}
      directory={{} as never}
      permissions={["view"]}
      data={keys.map((key) => ({ Versions: [{ ID: "v1" }], ...key }))}
      setTab={() => {}}
      navigate={() => {}}
      open={() => {}}
      refresh={() => {}}
      onReset={() => {}}
    />,
  );
  return Object.fromEntries(
    keys.map((key) => {
      const row = screen.getByText(String(key.Name)).closest("tr")!;
      return [
        String(key.Name),
        within(row).getAllByRole("cell")[2].textContent,
      ];
    }),
  );
}

test("an explicit empty grant list shows that the key grants nothing", () => {
  expect(
    grantCells([
      { ID: "1", Name: "no-lists", Models: [], Providers: [] },
      { ID: "2", Name: "no-models", Models: [], Providers: ["openai"] },
      { ID: "3", Name: "no-providers", Models: ["fast"], Providers: [] },
      { ID: "4", Name: "empty-and-omitted", Models: [], Providers: null },
    ]),
  ).toEqual({
    "no-lists": "Grants nothing",
    "no-models": "Grants nothing",
    "no-providers": "Grants nothing",
    "empty-and-omitted": "Grants nothing",
  });
});

test("omitted, non-empty and revoked grant lists keep their display", () => {
  expect(
    grantCells([
      { ID: "1", Name: "inherits", Models: null, Providers: null },
      { ID: "2", Name: "models-only", Models: ["fast"], Providers: null },
      {
        ID: "3",
        Name: "many",
        Models: ["a", "b", "c"],
        Providers: ["openai"],
      },
      {
        ID: "4",
        Name: "gone",
        Models: [],
        Providers: [],
        RevokedAt: "2026-01-02T03:04:05Z",
      },
    ]),
  ).toEqual({
    inherits: "All aliases",
    "models-only": "Models: fast",
    many: "Models: aModels: bModels: c+1",
    gone: "—",
  });
});

test("model and provider grants with the same name keep their kinds distinct", () => {
  expect(
    grantCells([
      { ID: "1", Name: "same-name", Models: ["foo"], Providers: ["foo"] },
    ]),
  ).toEqual({ "same-name": "Models: fooProviders: foo" });
});
