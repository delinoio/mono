// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, test } from "@rstest/core";
import { act, cleanup, fireEvent, screen } from "@testing-library/react";
import { createFakeApi } from "./testing/fake-api.ts";
import { renderApp, settle } from "./testing/render.tsx";

afterEach(() => {
  cleanup();
  window.localStorage.clear();
  document.documentElement.lang = "en";
  delete document.documentElement.dataset.theme;
});

test("Profile: treats a response without the profile as an incomplete read and retries before allowing a save", async () => {
  const api = createFakeApi();
  api.omitNextAccountRecords.add("GetProfile");
  const { queryClient } = renderApp("/account", { api });

  expect(
    await screen.findByText("Something went wrong. Try again."),
  ).toBeTruthy();
  expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
  expect(screen.queryByLabelText("Display name")).toBeNull();
  expect(screen.queryByRole("button", { name: "Save changes" })).toBeNull();
  expect(
    api.calls.filter((call) => call.method === "UpdateProfile"),
  ).toHaveLength(0);

  fireEvent.click(screen.getByRole("button", { name: "Try again" }));
  const nameInput = (await screen.findByLabelText(
    "Display name",
  )) as HTMLInputElement;
  expect(nameInput.value).toBe("Alex Kim");
  expect(screen.queryByText("Something went wrong. Try again.")).toBeNull();

  // An incomplete refresh keeps the loaded profile and offers a retry again.
  api.omitNextAccountRecords.add("GetProfile");
  await act(async () => {
    await queryClient.invalidateQueries();
  });
  await settle();
  expect(
    await screen.findByText("Something went wrong. Try again."),
  ).toBeTruthy();
  expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
  expect(nameInput.value).toBe("Alex Kim");
  expect(screen.getByRole("button", { name: "Save changes" })).toBeTruthy();
  expect(
    api.calls.filter((call) => call.method === "UpdateProfile"),
  ).toHaveLength(0);

  fireEvent.click(screen.getByRole("button", { name: "Try again" }));
  await act(async () => {
    await settle();
  });
  expect(screen.queryByText("Something went wrong. Try again.")).toBeNull();
  expect(nameInput.value).toBe("Alex Kim");
  expect(
    api.calls.filter((call) => call.method === "UpdateProfile"),
  ).toHaveLength(0);
});

test("Preferences: treats a response without the preferences as an incomplete read and retries before allowing a save", async () => {
  const api = createFakeApi();
  api.omitNextAccountRecords.add("GetPreferences");
  const { queryClient } = renderApp("/account/preferences", { api });

  expect(
    await screen.findByText("Something went wrong. Try again."),
  ).toBeTruthy();
  expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
  expect(screen.queryByRole("button", { name: "Save preferences" })).toBeNull();
  expect(screen.queryByRole("radio", { name: "System" })).toBeNull();
  expect(
    api.calls.filter((call) => call.method === "UpdatePreferences"),
  ).toHaveLength(0);

  fireEvent.click(screen.getByRole("button", { name: "Try again" }));
  const productUpdates = await screen.findByRole("switch", {
    name: "Product updates",
  });
  expect(productUpdates.getAttribute("aria-checked")).toBe("false");
  expect(screen.queryByText("Something went wrong. Try again.")).toBeNull();

  // An incomplete refresh keeps the loaded preferences and offers a retry again.
  api.omitNextAccountRecords.add("GetPreferences");
  await act(async () => {
    await queryClient.invalidateQueries();
  });
  await settle();
  expect(
    await screen.findByText("Something went wrong. Try again."),
  ).toBeTruthy();
  expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
  expect(
    screen
      .getByRole("switch", { name: "Product updates" })
      .getAttribute("aria-checked"),
  ).toBe("false");
  expect(screen.getByRole("button", { name: "Save preferences" })).toBeTruthy();
  expect(
    api.calls.filter((call) => call.method === "UpdatePreferences"),
  ).toHaveLength(0);

  fireEvent.click(screen.getByRole("button", { name: "Try again" }));
  await act(async () => {
    await settle();
  });
  expect(screen.queryByText("Something went wrong. Try again.")).toBeNull();
  expect(
    screen
      .getByRole("switch", { name: "Product updates" })
      .getAttribute("aria-checked"),
  ).toBe("false");
  expect(
    api.calls.filter((call) => call.method === "UpdatePreferences"),
  ).toHaveLength(0);
});
