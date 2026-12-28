// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  within,
} from "@testing-library/react";
import { MOCK_IDS } from "./mock/mock-api.ts";
import { renderConsole, settle } from "./test-support.tsx";

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
});

test("selecting the active sidebar link again adds no history entry", async () => {
  const previous = `/orgs/${MOCK_IDS.acme}/sandboxes`;
  const devices = `/orgs/${MOCK_IDS.acme}/devices`;
  renderConsole(previous);
  const nav = await screen.findByRole("navigation", { name: "Organization" });
  const click = async () => {
    await act(async () => {
      fireEvent.click(within(nav).getByRole("link", { name: "Devices" }));
    });
    await settle(60);
  };
  await click();
  await screen.findByRole("heading", { level: 1, name: "Devices" });
  const entries = window.history.length;

  await click();
  await click();

  expect(window.location.pathname).toBe(devices);
  expect(window.history.length).toBe(entries);
  await act(async () => {
    window.history.back();
    await new Promise((resolve) => setTimeout(resolve, 20));
  });
  expect(window.location.pathname).toBe(previous);
});
