// SPDX-License-Identifier: Apache-2.0
import { Code, ConnectError } from "@connectrpc/connect";
import { AccountAppearance } from "@delino/accounts-protos/v1/account_pb";
import { afterEach, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
} from "@testing-library/react";
import {
  accountPreferencesQueryOptions,
  accountProfileQueryOptions,
  createQueryClient,
} from "./api.ts";
import { createFakeApi, type FakeApi } from "./testing/fake-api.ts";
import {
  createDeferralRegistry,
  deferNextReply,
} from "./testing/form-submit-deferral.ts";
import { renderApp, settle } from "./testing/render.tsx";

const deferrals = createDeferralRegistry();

afterEach(() => {
  deferrals.releaseAll();
  cleanup();
  window.localStorage.clear();
  document.documentElement.lang = "en";
  delete document.documentElement.dataset.theme;
});

function renderWithRetries(path: string, api: FakeApi) {
  const queryClient = createQueryClient();
  // Keep the app's retry policy but skip the backoff between attempts.
  queryClient.setDefaultOptions({
    ...queryClient.getDefaultOptions(),
    queries: { ...queryClient.getDefaultOptions().queries, retryDelay: 0 },
  });
  renderApp(path, { api, queryClient });
}

function failRefresh(api: FakeApi, method: "GetProfile" | "GetPreferences") {
  for (let i = 0; i < 3; i++) {
    deferrals
      .deferNextCall(api, method)
      .fail(new ConnectError("offline", Code.Unavailable));
  }
}

function calls(api: FakeApi, method: string) {
  return api.calls.filter((call) => call.method === method);
}

test("Profile sends the saved name and later username after an empty update reply and three failed reads", async () => {
  const api = createFakeApi();
  api.accountProfile.displayName = "Original Name";
  api.omitNextAccountRecords.add("UpdateProfile");
  const update = deferrals.deferNextCall(api, "UpdateProfile");
  renderWithRetries("/account", api);
  const name = await screen.findByLabelText<HTMLInputElement>("Display name");
  const save = screen.getByRole<HTMLButtonElement>("button", {
    name: "Save changes",
  });
  fireEvent.change(name, { target: { value: "  First Name  " } });
  fireEvent.click(save);
  await waitFor(() => expect(calls(api, "UpdateProfile")).toHaveLength(1));
  fireEvent.change(screen.getByLabelText("Username"), {
    target: { value: "later" },
  });
  failRefresh(api, "GetProfile");
  await act(async () => update.release());
  await screen.findByRole("button", { name: "Try again" });
  await waitFor(() => expect(save.disabled).toBe(false));
  expect(calls(api, "GetProfile")).toHaveLength(4);
  expect(api.accountProfile.displayName).toBe("First Name");
  expect(screen.getByText("alex@delino.io")).toBeTruthy();
  fireEvent.click(save);
  await waitFor(() => expect(calls(api, "UpdateProfile")).toHaveLength(2));
  expect(calls(api, "UpdateProfile")[1]?.request).toMatchObject({
    displayName: "First Name",
    username: "later",
  });
});

test("Preferences sends the saved appearance and later switch edit after an empty update reply and three failed reads", async () => {
  const api = createFakeApi();
  api.accountPreferences.language = "";
  api.accountPreferences.timeZone = "";
  api.omitNextAccountRecords.add("UpdatePreferences");
  const update = deferrals.deferNextCall(api, "UpdatePreferences");
  renderWithRetries("/account/preferences", api);
  fireEvent.click(await screen.findByRole("radio", { name: "Light" }));
  fireEvent.click(
    screen.getByRole("switch", { name: "Billing and account notices" }),
  );
  const save = screen.getByRole<HTMLButtonElement>("button", {
    name: "Save preferences",
  });
  fireEvent.click(save);
  await waitFor(() => expect(calls(api, "UpdatePreferences")).toHaveLength(1));
  fireEvent.click(screen.getByRole("switch", { name: "Product updates" }));
  failRefresh(api, "GetPreferences");
  await act(async () => update.release());
  await screen.findByRole("button", { name: "Try again" });
  await waitFor(() => expect(save.disabled).toBe(false));
  expect(calls(api, "GetPreferences")).toHaveLength(4);
  expect(api.accountPreferences.appearance).toBe(AccountAppearance.LIGHT);
  fireEvent.click(save);
  await waitFor(() => expect(calls(api, "UpdatePreferences")).toHaveLength(2));
  expect(calls(api, "UpdatePreferences")[1]?.request).toMatchObject({
    appearance: AccountAppearance.LIGHT,
    language: "",
    timeZone: "",
    billingAndAccountNoticesEnabled: false,
    productUpdatesEnabled: true,
  });
});

test("Profile keeps a cleared username and photo across a return visit, a late read and an incomplete refresh", async () => {
  const api = createFakeApi();
  api.accountProfile.avatarUrl = "https://example.org/photo.png";
  api.omitNextAccountRecords.add("UpdateProfile");
  const update = deferrals.deferNextCall(api, "UpdateProfile");
  renderApp("/account", { api });
  fireEvent.change(await screen.findByLabelText("Username"), {
    target: { value: "" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Remove" }));
  fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
  await waitFor(() => expect(calls(api, "UpdateProfile")).toHaveLength(1));
  fireEvent.click(screen.getByRole("link", { name: "Preferences" }));
  await screen.findByRole("heading", { name: "Preferences", level: 1 });
  const read = deferNextReply(api, "GetProfile");
  try {
    fireEvent.click(screen.getByRole("link", { name: "Profile" }));
    const name = await screen.findByLabelText("Display name");
    expect(await read.captured).toMatchObject({
      profile: { username: "alexkim" },
    });
    fireEvent.change(name, { target: { value: "Later Name" } });
    api.omitNextAccountRecords.add("GetProfile");
    await act(async () => update.release());
    await screen.findByRole("button", { name: "Try again" });
    await act(async () => read.release());
    await settle();
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
    await waitFor(() => expect(calls(api, "UpdateProfile")).toHaveLength(2));
    expect(calls(api, "UpdateProfile")[1]?.request).toMatchObject({
      displayName: "Later Name",
      username: "",
      avatarUrl: "",
    });
  } finally {
    read.release();
  }
});

test("Preferences keeps an opt-out after returning during a save with an empty reply and incomplete refresh", async () => {
  const api = createFakeApi();
  api.accountPreferences.productUpdatesEnabled = true;
  api.omitNextAccountRecords.add("UpdatePreferences");
  const update = deferrals.deferNextCall(api, "UpdatePreferences");
  renderApp("/account/preferences", { api });
  fireEvent.click(
    await screen.findByRole("switch", { name: "Product updates" }),
  );
  fireEvent.click(screen.getByRole("button", { name: "Save preferences" }));
  await waitFor(() => expect(calls(api, "UpdatePreferences")).toHaveLength(1));
  fireEvent.click(screen.getByRole("link", { name: "Profile" }));
  await screen.findByLabelText("Display name");
  fireEvent.click(screen.getByRole("link", { name: "Preferences" }));
  fireEvent.click(await screen.findByRole("radio", { name: "Light" }));
  api.omitNextAccountRecords.add("GetPreferences");
  await act(async () => update.release());
  await screen.findByRole("button", { name: "Try again" });
  fireEvent.click(screen.getByRole("button", { name: "Save preferences" }));
  await waitFor(() => expect(calls(api, "UpdatePreferences")).toHaveLength(2));
  expect(calls(api, "UpdatePreferences")[1]?.request).toMatchObject({
    appearance: AccountAppearance.LIGHT,
    productUpdatesEnabled: false,
  });
});

test("Profile prefers the returned name and keeps a failed edit out of the cache", async () => {
  const api = createFakeApi();
  const { queryClient } = renderApp("/account", { api });
  const name = await screen.findByLabelText<HTMLInputElement>("Display name");
  const save = screen.getByRole<HTMLButtonElement>("button", {
    name: "Save changes",
  });
  const reply = deferNextReply<{ profile: FakeApi["accountProfile"] }>(
    api,
    "UpdateProfile",
  );
  try {
    fireEvent.change(name, { target: { value: "Submitted" } });
    fireEvent.click(save);
    (await reply.captured).profile.displayName = "Confirmed";
    api.omitNextAccountRecords.add("GetProfile");
    await act(async () => reply.release());
    await screen.findByRole("button", { name: "Try again" });
    await waitFor(() => expect(name.value).toBe("Confirmed"));
  } finally {
    reply.release();
  }
  api.failNext.set(
    "UpdateProfile",
    new ConnectError("save failed", Code.Unavailable),
  );
  fireEvent.change(name, { target: { value: "Draft" } });
  fireEvent.click(save);
  await waitFor(() => {
    expect(calls(api, "UpdateProfile")).toHaveLength(2);
    expect(save.disabled).toBe(false);
  });
  expect(name.value).toBe("Draft");
  expect(
    queryClient.getQueryData(
      accountProfileQueryOptions(api.transport).queryKey,
    ),
  ).toMatchObject({ profile: { displayName: "Confirmed" } });
});

test("Preferences prefers the returned settings and keeps a failed edit out of the cache", async () => {
  const api = createFakeApi();
  const { queryClient } = renderApp("/account/preferences", { api });
  const toggle = await screen.findByRole("switch", { name: "Product updates" });
  const save = screen.getByRole<HTMLButtonElement>("button", {
    name: "Save preferences",
  });
  const reply = deferNextReply<{ preferences: FakeApi["accountPreferences"] }>(
    api,
    "UpdatePreferences",
  );
  try {
    fireEvent.click(toggle);
    fireEvent.click(save);
    (await reply.captured).preferences.productUpdatesEnabled = false;
    api.omitNextAccountRecords.add("GetPreferences");
    await act(async () => reply.release());
    await screen.findByRole("button", { name: "Try again" });
    await waitFor(() =>
      expect(toggle.getAttribute("aria-checked")).toBe("false"),
    );
  } finally {
    reply.release();
  }
  api.failNext.set(
    "UpdatePreferences",
    new ConnectError("save failed", Code.Unavailable),
  );
  fireEvent.click(toggle);
  fireEvent.click(save);
  await waitFor(() => {
    expect(calls(api, "UpdatePreferences")).toHaveLength(2);
    expect(save.disabled).toBe(false);
  });
  expect(toggle.getAttribute("aria-checked")).toBe("true");
  expect(
    queryClient.getQueryData(
      accountPreferencesQueryOptions(api.transport).queryKey,
    ),
  ).toMatchObject({ preferences: { productUpdatesEnabled: false } });
});

test.each([
  ["/account", "Save changes", "GetProfile", "UpdateProfile"],
  [
    "/account/preferences",
    "Save preferences",
    "GetPreferences",
    "UpdatePreferences",
  ],
] as const)(
  "%s must read an evicted record before another save",
  async (path, label, read, update) => {
    const api = createFakeApi();
    const { queryClient } = renderApp(path, { api });
    const save = await screen.findByRole("button", { name: label });
    const options =
      read === "GetProfile"
        ? accountProfileQueryOptions
        : accountPreferencesQueryOptions;
    queryClient.removeQueries({ queryKey: options(api.transport).queryKey });
    api.omitNextAccountRecords.add(read);
    fireEvent.click(save);
    fireEvent.click(await screen.findByRole("button", { name: "Try again" }));
    expect(calls(api, update)).toHaveLength(0);
    fireEvent.click(await screen.findByRole("button", { name: label }));
    await waitFor(() => expect(calls(api, update)).toHaveLength(1));
  },
);
