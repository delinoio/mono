// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, test } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from "@testing-library/react";
import { ResultContent } from "./result";

afterEach(() => {
  cleanup();
});

test("model comparison distinguishes tiered base rates from flat rates", () => {
  const tiered = {
    Provider: "tiered-provider",
    ID: "tiered-model",
    Context: 8192,
    InputUSD: "0.000001",
    OutputUSD: "0.000002",
    CachedUSD: "0.00000005",
    Tiers: [{ AboveInput: 4096, InputUSD: "0.000012" }],
    Stale: false,
  };
  const flat = {
    Provider: "flat-provider",
    ID: "flat-model",
    Context: 8192,
    InputUSD: "0.000001",
    OutputUSD: "0.000002",
    Stale: false,
  };
  render(
    <ResultContent
      method="model.compare"
      data={[tiered, flat]}
      oneTime={false}
    />,
  );

  const tieredCard = within(
    screen
      .getByRole("heading", { name: "tiered-provider / tiered-model" })
      .closest("article")!,
  );
  const flatCard = within(
    screen
      .getByRole("heading", { name: "flat-provider / flat-model" })
      .closest("article")!,
  );

  expect(tieredCard.getByText("Tiered")).toBeTruthy();
  expect(
    tieredCard.getByText("Cached / 1M").nextElementSibling?.textContent,
  ).toBe("$0.05");
  const tierRow = tieredCard.getByText("Above 4,096 tokens").closest("div")!;
  expect(tierRow.textContent).toContain("Input / 1M $12.00");
  expect(tierRow.textContent).toContain("Output / 1M $2.00");
  expect(tierRow.textContent).toContain("Cached / 1M $12.00");

  expect(flatCard.queryByText("Tiered")).toBeNull();
  expect(flatCard.queryByText("Above 4,096 tokens")).toBeNull();
  expect(flatCard.queryByText("Cached / 1M")).toBeNull();

  const raw = tieredCard.getByText("Raw JSON").closest("details")!;
  fireEvent.click(tieredCard.getByText("Raw JSON"));
  expect(raw.open).toBe(true);
  const json = raw.querySelector("pre")?.textContent ?? "";
  expect(json).toContain('"AboveInput": 4096');
  expect(json).toContain('"InputUSD": "0.000012"');
  expect(json).toContain('"CachedUSD": "0.00000005"');
});
