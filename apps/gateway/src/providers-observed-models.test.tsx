// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, test } from "@rstest/core";
import { cleanup, render, screen } from "@testing-library/react";
import type { Values } from "./operations";
import { ProvidersPage } from "./pages/providers";
import type { PageContext } from "./pages/types";

afterEach(cleanup);

function renderProviders(rows: Values[]) {
  const context = {
    permissions: [],
    data: rows,
    open: () => {},
    setTab: () => {},
  };
  render(<ProvidersPage {...(context as unknown as PageContext)} />);
}

function kpi(label: string): string {
  const card = screen
    .getByText(label, {
      selector: ".kpi-card *",
    })
    .closest("article");
  return (card as HTMLElement).textContent ?? "";
}

// A route model as `provider.list` returns it when it has no recorded attempts.
const unobservedModel: Values = {
  Attempts: 0,
  SuccessRate: null,
  MeanLatencyMS: null,
  Status: "unknown",
  LastObserved: "0001-01-01T00:00:00Z",
  LastProbe: "0001-01-01T00:00:00Z",
};

test("a configured model without observations is not counted as observed", () => {
  renderProviders([
    {
      Name: "acme",
      BaseURL: "https://api.example.org/v1",
      Models: { "gpt-5": unobservedModel },
    },
  ]);
  expect(screen.getByText("gpt-5")).toBeTruthy();
  expect(screen.getByText("Unknown")).toBeTruthy();
  expect(screen.getByText("No samples")).toBeTruthy();
  expect(kpi("Observed models")).toBe(
    "Observed models00 healthy · 0 stale/degraded",
  );
});

test("only models with observations are counted as observed", () => {
  renderProviders([
    {
      Name: "openai",
      BaseURL: "https://api.openai.com/v1",
      Models: {
        "gpt-5": {
          Attempts: 12,
          SuccessRate: 0.95,
          MeanLatencyMS: 120,
          Status: "healthy",
          LastObserved: "2026-01-02T03:04:05Z",
        },
        "gpt-4.1": unobservedModel,
      },
    },
  ]);
  expect(kpi("Observed models")).toBe(
    "Observed models11 healthy · 0 stale/degraded",
  );
});
