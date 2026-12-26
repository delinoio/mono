// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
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

/**
 * Signs in as an owner on the sync tab. The test changes `providers` to change
 * the catalog of the next workspace refresh. A `model.status` request for a
 * provider in `held` stays pending until the test calls its function, and one
 * for a provider in `failing` fails.
 */
function openSyncStatus(providers: string[]) {
  const catalog = {
    providers,
    failing: new Set<string>(),
    held: new Map<string, (() => void) | null>(),
    requests: [] as string[],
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
        Permissions: { w: ["manage_keys", "manage", "view"] },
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
      if (catalog.held.has(Provider)) {
        await new Promise<void>((release) =>
          catalog.held.set(Provider, release),
        );
      }
      if (catalog.failing.has(Provider)) {
        return Response.json({ code: "internal" }, { status: 500 });
      }
    }
    return Response.json({
      resultJson: JSON.stringify(results[action] ?? []),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/models/sync");
  render(<Console />);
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
  expect(loading()).toBeNull();
});

test("providers that follow an empty catalog get their status", async () => {
  const catalog = openSyncStatus([]);
  await screen.findByText("No synced providers yet");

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
  expect(catalog.requests).toEqual(["alpha", "beta"]);
});
