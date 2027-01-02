// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  within,
} from "@testing-library/react";
import { MOCK_IDS } from "./mock/mock-api.ts";
import { renderConsole } from "./test-support.tsx";

const WAIT = { timeout: 10_000 };

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

describe("Snapshots view history", () => {
  test("adds a history entry when opening Templates and returns to Snapshots on Back", async () => {
    const sandboxes = `/orgs/${MOCK_IDS.acme}/sandboxes`;
    const snapshots = `/orgs/${MOCK_IDS.acme}/snapshots`;
    renderConsole(sandboxes);
    await screen.findByRole("heading", { level: 1, name: "Sandboxes" }, WAIT);
    const nav = await screen.findByRole(
      "navigation",
      { name: "Organization" },
      WAIT,
    );

    await act(async () => {
      fireEvent.click(within(nav).getByRole("link", { name: "Snapshots" }));
      await new Promise((resolve) => setTimeout(resolve, 20));
    });
    await screen.findByRole("list", { name: "Snapshots" }, WAIT);
    expect(window.location.pathname).toBe(snapshots);
    expect(window.location.search).toBe("");
    const entries = window.history.length;

    await act(async () => {
      fireEvent.click(screen.getByRole("radio", { name: /^Templates \(/ }));
    });
    await screen.findByRole("list", { name: "Templates" }, WAIT);
    expect(window.location.pathname).toBe(snapshots);
    expect(window.location.search).toBe("?tab=templates");
    expect(window.history.length).toBe(entries + 1);

    await act(async () => {
      window.history.back();
      await new Promise((resolve) => setTimeout(resolve, 20));
    });
    await screen.findByRole("list", { name: "Snapshots" }, WAIT);
    expect(window.location.pathname).toBe(snapshots);
    expect(window.location.search).toBe("");
  });
});
