// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { Console } from "./console";
import { rememberSession, type Values } from "./operations";

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  rs.restoreAllMocks();
});

const failedTrace: Values = {
  ID: "req-failed",
  Alias: "chat",
  Provider: "openai",
  Model: "gpt-5",
  Status: "failed",
  DurationMS: 250,
  MicroUSD: 0,
  Attempts: [
    {
      Provider: "openai",
      Model: "gpt-5",
      Status: 502,
      Code: "upstream_failed",
      DurationMS: 250,
    },
  ],
};

const meteredTrace: Values = {
  ID: "req-metered",
  Alias: "chat",
  Provider: "openai",
  Model: "gpt-5",
  Status: "completed",
  DurationMS: 420,
  MicroUSD: 1000,
  Tokens: 20,
  Attempts: [
    {
      Provider: "openai",
      Model: "gpt-5",
      Status: 200,
      DurationMS: 420,
    },
  ],
};

function requestCard() {
  const label = screen.getByText("Metered requests", {
    selector: ".kpi-label",
  });
  const card = label.closest("article")!;
  return {
    value: card.querySelector(".value")?.textContent,
    caption: card.querySelector(".kpi-caption")?.textContent,
  };
}

function navigate(page: string) {
  const navigation = screen.getByRole("navigation", { name: "Workspace" });
  fireEvent.click(within(navigation).getByRole("button", { name: page }));
}

test("Overview labels its request count as metered separately from the Requests log", async () => {
  let requestRows: Values[] = [failedTrace];
  const results: Values = {
    "identity.list": {
      Actor: "owner",
      Workspaces: [{ ID: "w", Name: "Workspace one" }],
      Permissions: { w: ["view", "use", "manage"] },
    },
    "usage.get": { Requests: 0, Tokens: 0, MicroUSD: 0 },
    "request.list": requestRows,
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    const input = JSON.parse(inputJson);
    const result =
      action === "request.get"
        ? requestRows.find((row) => row.ID === input.ID)
        : results[action];
    return Response.json({
      requestId: "request-1",
      resultJson: JSON.stringify(result ?? []),
    });
  });
  rememberSession(window, { ID: "local" });
  render(<Console />);

  await waitFor(() =>
    expect(requestCard()).toEqual({
      value: "0",
      caption: "Excludes confirmed non-billable requests",
    }),
  );

  navigate("Requests");
  expect(
    await screen.findByRole("button", { name: "Inspect req-failed" }),
  ).toBeTruthy();
  expect(await screen.findByText("Request trace · req-failed")).toBeTruthy();
  expect(
    screen.queryByRole("button", { name: "Inspect req-metered" }),
  ).toBeNull();

  results["usage.get"] = { Requests: 1, Tokens: 20, MicroUSD: 1000 };
  requestRows = [meteredTrace, failedTrace];
  results["request.list"] = requestRows;
  navigate("Overview");
  await waitFor(() =>
    expect(requestCard()).toEqual({
      value: "1",
      caption: "Excludes confirmed non-billable requests",
    }),
  );
  expect(await screen.findByText("Metered requests: 1")).toBeTruthy();

  navigate("Requests");
  expect(
    await screen.findByRole("button", { name: "Inspect req-metered" }),
  ).toBeTruthy();
  expect(
    screen.getByRole("button", { name: "Inspect req-failed" }),
  ).toBeTruthy();
  expect(await screen.findByText("Request trace · req-metered")).toBeTruthy();
});
