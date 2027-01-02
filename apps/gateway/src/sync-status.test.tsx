// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from "@testing-library/react";
import { StrictMode } from "react";
import { Console } from "./console";
import { rememberSession, type Values } from "./operations";

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  rs.restoreAllMocks();
});

/**
 * Signs in as an owner on the sync tab. The test changes `providers` to change
 * the catalog of the next workspace refresh. A `model.status` request for a
 * provider in `held` stays pending until the test calls its function, and one
 * for a provider in `failing` fails.
 */
function openSyncStatus(
  providers: string[],
  permissions = ["manage_keys", "manage", "view"],
  strict = true,
) {
  const catalog = {
    providers,
    failing: new Set<string>(),
    held: new Map<string, (() => void) | null>(),
    requests: [] as string[],
    statuses: new Map<string, Values>(),
    syncs: new Map<string, () => Values>(),
  };
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action, inputJson } = JSON.parse(String(options?.body));
    const results: Values = {
      "identity.list": {
        Actor: "owner",
        InstallationOwner: true,
        Users: [{ ID: "owner", Email: "owner@example.org" }],
        Organizations: [],
        Teams: [],
        Workspaces: [{ ID: "w", Name: "Workspace one" }],
        Services: [],
        Bindings: [],
        Permissions: { w: permissions },
      },
      "config.get": {},
      "model.list": catalog.providers.map((Provider) => ({
        Provider,
        ID: `${Provider}-model`,
      })),
      "model.status": {
        LastSuccess: "2026-12-01T00:00:00Z",
        LastAttempt: "2026-12-01T00:00:00Z",
        Failed: false,
      },
    };
    if (action === "model.status") {
      const { Provider } = JSON.parse(inputJson) as { Provider: string };
      catalog.requests.push(Provider);
      const status = catalog.statuses.get(Provider);
      const failing = catalog.failing.has(Provider);
      if (catalog.held.has(Provider)) {
        await new Promise<void>((release) =>
          catalog.held.set(Provider, release),
        );
      }
      if (failing) {
        return Response.json({ code: "internal" }, { status: 500 });
      }
      if (status) results[action] = status;
    }
    if (action === "model.sync") {
      const { Provider } = JSON.parse(inputJson) as { Provider: string };
      const sync = catalog.syncs.get(Provider);
      if (sync) results[action] = sync();
    }
    return Response.json({
      resultJson: JSON.stringify(results[action] ?? []),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/models/sync");
  render(
    strict ? (
      <StrictMode>
        <Console />
      </StrictMode>
    ) : (
      <Console />
    ),
  );
  return catalog;
}

function row(provider: string) {
  return within(screen.getByText(provider).closest<HTMLElement>(".inset-row")!);
}

async function settled(provider: string) {
  await expect
    .poll(
      () => screen.queryByText(provider) && row(provider).queryByText("Synced"),
    )
    .toBeTruthy();
  expect(row(provider).getByText(/^Last success:/)).toBeTruthy();
}

const loading = () => screen.queryByText("Loading status…");

function refreshWorkspace() {
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
}

function leaveAndReturn() {
  fireEvent.click(screen.getByRole("tab", { name: /^Catalog/ }));
  fireEvent.click(screen.getByRole("tab", { name: "Sync status" }));
}

test("the first open requests the status of each provider", async () => {
  const catalog = openSyncStatus(["alpha", "beta"]);
  await settled("alpha");
  await settled("beta");
  expect(catalog.requests).toEqual(["alpha", "beta"]);
});

test("results and lookup errors settle while another provider is still pending", async () => {
  const catalog = openSyncStatus(["alpha", "beta", "error", "manual", "stale"]);
  const zeroTime = "0001-01-01T00:00:00Z";
  catalog.held.set("beta", null);
  catalog.failing.add("error");
  catalog.statuses.set("manual", {
    LastSuccess: zeroTime,
    LastAttempt: zeroTime,
    Failed: false,
  });
  catalog.statuses.set("stale", {
    LastSuccess: "2026-12-01T00:00:00Z",
    LastAttempt: "2026-12-02T00:00:00Z",
    Failed: true,
  });

  await settled("alpha");
  expect(await row("error").findByText("Status check failed")).toBeTruthy();
  expect(row("error").getByText(/Request failed\./)).toBeTruthy();
  expect(await row("manual").findByText("Never synced")).toBeTruthy();
  expect(
    row("manual").getByText("Last success: — · Last attempt: —"),
  ).toBeTruthy();
  expect(await row("stale").findByText("Last sync failed")).toBeTruthy();
  expect(row("stale").getByText(/^Last success:/)).toBeTruthy();
  expect(screen.getAllByText("Synced")).toHaveLength(1);
  expect(screen.getAllByText("Loading status…")).toHaveLength(1);
  expect(row("beta").getByText("Pending")).toBeTruthy();
  expect(row("beta").getByText("Loading status…")).toBeTruthy();

  catalog.held.get("beta")!();
  await settled("beta");
  expect(loading()).toBeNull();
});

test("a stale lookup cannot replace the result for a provider that was removed and re-added", async () => {
  const catalog = openSyncStatus(["alpha", "beta"]);
  catalog.held.set("beta", null);
  catalog.failing.add("beta");
  await settled("alpha");
  await expect.poll(() => catalog.held.get("beta")).toBeTruthy();
  const release = catalog.held.get("beta")!;

  catalog.providers = ["alpha"];
  refreshWorkspace();
  await expect.poll(() => screen.queryByText("beta")).toBeNull();
  expect(screen.getByRole("button", { name: "Refresh status" })).toBeTruthy();

  catalog.held.delete("beta");
  catalog.failing.delete("beta");
  catalog.providers = ["alpha", "beta"];
  refreshWorkspace();
  await settled("beta");

  await act(async () => release());
  expect(row("beta").getByText("Synced")).toBeTruthy();
  expect(row("beta").queryByText("Status check failed")).toBeNull();
  expect(catalog.requests).toEqual(["alpha", "beta", "beta"]);
});

test("a provider that a refresh adds gets its status", async () => {
  const catalog = openSyncStatus(["alpha"]);
  await settled("alpha");

  catalog.held.set("beta", null);
  catalog.providers = ["alpha", "beta"];
  refreshWorkspace();
  await expect.poll(() => catalog.held.get("beta")).toBeTruthy();
  // The console sends this request from an effect, and React renders the
  // pending state in a later task. Wait for the text, not only the request.
  await expect
    .poll(() => row("beta").queryByText("Loading status…"))
    .toBeTruthy();
  // Only the added provider is pending. The loaded row keeps its state.
  expect(row("alpha").getByText("Synced")).toBeTruthy();

  catalog.held.get("beta")!();
  await settled("beta");
  expect(loading()).toBeNull();
  expect(catalog.requests).toEqual(["alpha", "beta"]);

  leaveAndReturn();
  await settled("beta");
  expect(loading()).toBeNull();
  expect(catalog.requests).toEqual(["alpha", "beta"]);
});

test("a failed status of an added provider shows the failure", async () => {
  const catalog = openSyncStatus(["alpha"]);
  await settled("alpha");

  catalog.failing.add("beta");
  catalog.providers = ["alpha", "beta"];
  refreshWorkspace();
  await expect.poll(() => screen.queryByText(/Request failed\./)).toBeTruthy();
  expect(row("beta").getByText(/Request failed\./)).toBeTruthy();
  expect(row("beta").getByText("Status check failed")).toBeTruthy();
  expect(loading()).toBeNull();
});

test("a failed status read replaces Pending with a failure alert", async () => {
  const catalog = openSyncStatus(["alpha"]);
  catalog.failing.add("alpha");

  await screen.findByText("alpha");
  const alert = await row("alpha").findByRole("alert");
  expect(alert.textContent).toMatch(/Request failed\./);
  expect(row("alpha").getByText("Status check failed")).toBeTruthy();
  expect(row("alpha").queryByText("Pending")).toBeNull();
  expect(loading()).toBeNull();
  expect(screen.getByRole("button", { name: "Refresh status" })).toBeTruthy();
});

test("a failed status during a two-provider refresh replaces Pending with a failure alert", async () => {
  const catalog = openSyncStatus(["alpha", "beta"]);
  await settled("alpha");
  await settled("beta");

  catalog.failing.add("alpha");
  fireEvent.click(screen.getByRole("button", { name: "Refresh status" }));
  const alert = await row("alpha").findByRole("alert");
  expect(alert.textContent).toMatch(/Request failed\./);
  expect(row("alpha").getByText("Status check failed")).toBeTruthy();
  expect(row("alpha").queryByText("Pending")).toBeNull();
  await settled("beta");
});

test("a viewer without model sync permission sees the Check provider guidance", async () => {
  openSyncStatus([], ["view"]);
  await screen.findByText("No synced providers yet");

  expect(
    screen.getByText(
      "Select “Check provider” to see the status of a provider’s last sync. A workspace administrator can sync models.",
    ),
  ).toBeTruthy();
  expect(screen.getByRole("button", { name: "Check provider" })).toBeTruthy();
  expect(screen.queryByRole("button", { name: "Sync models" })).toBeNull();
  expect(screen.queryByText(/Sync models/)).toBeNull();
});

test("providers that follow an empty catalog get their status", async () => {
  const catalog = openSyncStatus([]);
  await screen.findByText("No synced providers yet");
  expect(screen.getByRole("button", { name: "Sync models" })).toBeTruthy();
  expect(
    screen.getByText(
      "Select “Sync models” to import a provider’s model list. “Check provider” shows the status of its last sync.",
    ),
  ).toBeTruthy();

  catalog.providers = ["gamma"];
  refreshWorkspace();
  await settled("gamma");

  leaveAndReturn();
  await settled("gamma");
  expect(loading()).toBeNull();
  expect(catalog.requests).toEqual(["gamma"]);
});

test("refresh status requests every provider again", async () => {
  const catalog = openSyncStatus(["alpha"]);
  await settled("alpha");
  catalog.providers = ["alpha", "beta"];
  refreshWorkspace();
  await settled("beta");

  catalog.requests.length = 0;
  catalog.failing.add("alpha");
  fireEvent.click(screen.getByRole("button", { name: "Refresh status" }));
  await expect
    .poll(() => row("alpha").queryByText(/Request failed\./))
    .toBeTruthy();
  await settled("beta");
  expect(row("alpha").getByText("Status check failed")).toBeTruthy();
  expect(catalog.requests).toEqual(["alpha", "beta"]);
});

test("each sync now action names its provider", async () => {
  openSyncStatus(["alpha", "beta"]);
  await settled("alpha");
  await settled("beta");

  expect(
    row("alpha").getByRole("button", { name: "Sync now for alpha" }),
  ).toBeTruthy();
  expect(
    row("beta").getByRole("button", { name: "Sync now for beta" }),
  ).toBeTruthy();
  expect(screen.queryByRole("button", { name: "Sync now" })).toBeNull();
});

test("a successful sync now refreshes the status row", async () => {
  const catalog = openSyncStatus(["alpha"], undefined, false);
  const april = {
    LastSuccess: "2026-04-01T00:00:00Z",
    LastAttempt: "2026-04-02T00:00:00Z",
    Failed: true,
  };
  const may = {
    LastSuccess: "2026-05-01T00:00:00Z",
    LastAttempt: "2026-05-02T00:00:00Z",
    Failed: false,
  };
  catalog.statuses.set("alpha", april);
  await expect
    .poll(
      () =>
        screen.queryByText("alpha") &&
        row("alpha").queryByText("Last sync failed"),
    )
    .toBeTruthy();
  catalog.requests.length = 0;
  catalog.syncs.set("alpha", () => {
    catalog.statuses.set("alpha", may);
    return may;
  });

  fireEvent.click(
    row("alpha").getByRole("button", { name: "Sync now for alpha" }),
  );
  const dialog = within(screen.getByRole("dialog"));
  fireEvent.click(dialog.getByRole("button", { name: "Sync models" }));
  await dialog.findByText(/Request ID/);
  fireEvent.click(dialog.getByRole("button", { name: "Close" }));
  await expect.poll(() => screen.queryByRole("dialog")).toBeNull();

  await expect.poll(() => row("alpha").queryByText("Synced")).toBeTruthy();
  expect(catalog.requests).toEqual(["alpha"]);
  const shown = screen
    .getByText("alpha")
    .closest<HTMLElement>(".inset-row")!.textContent;
  fireEvent.click(screen.getByRole("button", { name: "Refresh status" }));
  await settled("alpha");
  expect(
    screen.getByText("alpha").closest<HTMLElement>(".inset-row")!.textContent,
  ).toBe(shown);
});

test("a successful check provider refreshes the status row with a later failure", async () => {
  const catalog = openSyncStatus(["alpha"], undefined, false);
  const may = {
    LastSuccess: "2026-05-01T00:00:00Z",
    LastAttempt: "2026-05-02T00:00:00Z",
    Failed: false,
  };
  const june = {
    LastSuccess: "2026-05-01T00:00:00Z",
    LastAttempt: "2026-06-02T00:00:00Z",
    Failed: true,
  };
  catalog.statuses.set("alpha", may);
  await settled("alpha");
  catalog.requests.length = 0;
  catalog.statuses.set("alpha", june);

  fireEvent.click(screen.getByRole("button", { name: "Check provider" }));
  const dialog = within(screen.getByRole("dialog"));
  fireEvent.change(dialog.getByLabelText("Provider name"), {
    target: { value: "alpha" },
  });
  fireEvent.click(dialog.getByRole("button", { name: "Sync status" }));
  await dialog.findByText(/Request ID/);
  fireEvent.click(dialog.getByRole("button", { name: "Close" }));
  await expect.poll(() => screen.queryByRole("dialog")).toBeNull();

  await expect
    .poll(() => row("alpha").queryByText("Last sync failed"))
    .toBeTruthy();
  expect(row("alpha").queryByText("Synced")).toBeNull();
  expect(catalog.requests).toEqual(["alpha", "alpha"]);
});
