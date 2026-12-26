// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, test } from "@rstest/core";
import { cleanup, render, screen } from "@testing-library/react";
import type { Values } from "./operations";
import { UsagePage } from "./pages/observability";
import type { PageContext } from "./pages/types";

afterEach(cleanup);

// A record as `usage.list` returns it: metering.Record has no Unsettled field.
function record(Basis: string): Values {
  return { Model: "m", Basis, MicroUSD: 0, Usage: { Input: 1, Output: 1 } };
}

function requestsKpi(bases: string[]) {
  const context = { permissions: [], data: bases.map(record) };
  render(<UsagePage {...(context as unknown as PageContext)} />);
  const card = screen.getByText("Requests", { selector: ".kpi-card *" });
  return (card.closest("article") as HTMLElement).textContent;
}

test("a record with an unknown basis is counted as unsettled", () => {
  expect(requestsKpi(["provider", "unknown"])).toBe(
    "Requests21 estimated / unsettled",
  );
});

test("an estimated record is still counted", () => {
  expect(requestsKpi(["estimated", "measured"])).toBe(
    "Requests21 estimated / unsettled",
  );
});

test("records with settled bases read All settled", () => {
  expect(requestsKpi(["provider", "measured", "free"])).toBe(
    "Requests3All settled",
  );
});
