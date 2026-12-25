// SPDX-License-Identifier: Apache-2.0
import { describe, expect, test } from "@rstest/core";
import {
  act,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { connection, FakeBackend, stale } from "../testing/fake-backend.ts";
import { renderApp } from "../testing/render.tsx";
import { anyDashHref } from "../tools.ts";
import { ServiceId } from "../types.ts";
import type { SyncStatus } from "./sync-settings.tsx";

const status = (fields: Partial<SyncStatus>): SyncStatus => ({
  available: true,
  state: "off",
  account: null,
  copyExists: null,
  lastSyncedAtMs: null,
  failure: null,
  ...fields,
});

const input = (label: string, value: string) =>
  fireEvent.input(screen.getByLabelText(label), { target: { value } });

test("the settings open although the vault is not usable", async () => {
  renderApp(
    new FakeBackend().on("vault_status", () => "key-missing"),
    "#/settings",
  );
  expect(await screen.findByLabelText("Language")).toBeTruthy();
});

describe("settings sync", () => {
  test("a new passphrase must be long and entered two times", async () => {
    let current = status({
      state: "passphrase-needed",
      account: "dev@example.com",
      copyExists: false,
    });
    const backend = new FakeBackend()
      .on("sync_read", () => current)
      .on("sync_set_up", () => {
        current = status({ state: "on", copyExists: true });
        return current;
      });
    renderApp(backend, "#/settings");
    await screen.findByLabelText("Passphrase");
    const submit = () =>
      fireEvent.click(screen.getByRole("button", { name: "Turn on sync" }));
    input("Passphrase", "short");
    submit();
    expect(await screen.findByText("Use 12 to 1000 characters.")).toBeTruthy();
    input("Passphrase", "a long passphrase");
    submit();
    expect(await screen.findByText(/are not the same/)).toBeTruthy();
    expect(backend.argsOf("sync_set_up")).toEqual([]);
    input("Repeat the passphrase", "a long passphrase");
    submit();
    expect(
      await screen.findByRole("button", { name: "Sync now" }),
    ).toBeTruthy();
    expect(backend.argsOf("sync_set_up")).toEqual([
      { passphrase: "a long passphrase" },
    ]);
  });

  test("a copy of another device needs its passphrase", async () => {
    let current = status({ state: "passphrase-needed", copyExists: false });
    const backend = new FakeBackend()
      .on("sync_read", () => current)
      .on("sync_set_up", () => {
        current = status({ state: "passphrase-needed", copyExists: true });
        throw { code: "sync-copy-exists" };
      })
      .on("sync_unlock", () => {
        throw { code: "sync-passphrase-wrong" };
      });
    renderApp(backend, "#/settings");
    await screen.findByLabelText("Passphrase");
    input("Passphrase", "a long passphrase");
    input("Repeat the passphrase", "a long passphrase");
    fireEvent.click(screen.getByRole("button", { name: "Turn on sync" }));
    const unlock = await screen.findByRole("button", { name: "Open the copy" });
    input("Passphrase", "another passphrase");
    fireEvent.click(unlock);
    expect(await screen.findByText(/does not open the copy/)).toBeTruthy();
  });

  test("the deletion of the copy names the account", async () => {
    const backend = new FakeBackend()
      .on("sync_read", () =>
        status({ state: "on", account: "dev@example.com", copyExists: true }),
      )
      .on("sync_copy_delete", () => status({}));
    renderApp(backend, "#/settings");
    fireEvent.click(
      await screen.findByRole("button", { name: "Delete the copy" }),
    );
    const dialog = await screen.findByRole("alertdialog");
    expect(dialog.textContent).toContain("dev@example.com");
    fireEvent.click(within(dialog).getByRole("button", { name: "Delete" }));
    await waitFor(() =>
      expect(backend.argsOf("sync_copy_delete")).toEqual([
        { account: "dev@example.com" },
      ]),
    );
  });
});

test("a sync in the background shows the connections of other devices", async () => {
  let syncedAt = 1;
  const backend = new FakeBackend().on("sync_read", () =>
    status({ state: "on", lastSyncedAtMs: syncedAt }),
  );
  renderApp(backend, anyDashHref());
  await screen.findByText("Connect your first service");
  backend.connections = [connection(ServiceId.Grafana, "From my phone")];
  syncedAt = 2;
  // The focus reads the state again without a wait for the next interval.
  await act(async () => {
    window.dispatchEvent(new Event("visibilitychange"));
  });
  expect((await screen.findAllByText("From my phone")).length).toBeGreaterThan(
    0,
  );
});

test("a sync that replaces a token drops the data of the old one", async () => {
  let syncedAt = 1;
  const lab = connection(ServiceId.Grafana, "Lab");
  const backend = new FakeBackend([lab])
    .on("sync_read", () => status({ state: "on", lastSyncedAtMs: syncedAt }))
    .on("grafana_alerts_list", () => stale([], "credential-expired"));
  renderApp(backend, anyDashHref());
  await screen.findByRole("list", { name: "Needs attention" });

  // The new token works, but Grafana does not answer yet.
  backend.connections = [{ ...lab, credentialRevision: "2" }];
  backend.on("grafana_alerts_list", () => stale(null, "unreachable"));
  syncedAt = 2;
  await act(async () => {
    window.dispatchEvent(new Event("visibilitychange"));
  });
  const main = within(screen.getByRole("main"));
  expect(await main.findByText("Not available")).toBeTruthy();
  expect(main.queryByRole("list", { name: "Needs attention" })).toBeNull();
});

describe("the relay", () => {
  test("changes only after the warning and the confirmation", async () => {
    const backend = new FakeBackend().on("relay_update", () => ({}));
    renderApp(backend, "#/settings");
    fireEvent.click(
      await screen.findByRole("button", { name: "Use your own relay" }),
    );
    input("Address of the relay", "http://10.0.0.2");
    const change = screen.getByRole("button", { name: "Change relay" });
    fireEvent.click(change);
    expect(await screen.findByText(/Accept HTTP for this server/)).toBeTruthy();
    fireEvent.click(screen.getByRole("checkbox"));
    fireEvent.click(change);
    const dialog = await screen.findByRole("alertdialog", {
      name: "Change the relay?",
    });
    expect(backend.argsOf("relay_update")).toEqual([]);
    fireEvent.click(
      within(dialog).getByRole("button", { name: "Change relay" }),
    );
    await waitFor(() =>
      expect(backend.argsOf("relay_update")).toEqual([
        {
          server: {
            type: "url",
            url: "http://10.0.0.2",
            acceptInsecureHttp: true,
          },
        },
      ]),
    );
  });
});
