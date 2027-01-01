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
import { VirtualKeysPage } from "./pages/access-policy";

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  rs.restoreAllMocks();
});

// The Grants cell of each row, keyed by the key name, as visible text.
function grantCells(keys: Values[]) {
  render(
    <VirtualKeysPage
      page="Virtual keys"
      session={{ ID: "local" }}
      directory={{} as never}
      permissions={["view"]}
      data={keys.map((key) => ({ Versions: [{ ID: "v1" }], ...key }))}
      setTab={() => {}}
      navigate={() => {}}
      open={() => {}}
      refresh={() => {}}
      onReset={() => {}}
    />,
  );
  return Object.fromEntries(
    keys.map((key) => {
      // Ephemeral child rows prefix the key name with an indent arrow.
      const label = key.ParentID ? `↳ ${String(key.Name)}` : String(key.Name);
      const row = screen
        .getByText(label, { selector: ".cell-strong" })
        .closest("tr")!;
      return [
        String(key.Name),
        within(row).getAllByRole("cell")[2].textContent,
      ];
    }),
  );
}

test("an explicit empty grant list shows that the key grants nothing", () => {
  expect(
    grantCells([
      { ID: "1", Name: "no-lists", Models: [], Providers: [] },
      { ID: "2", Name: "no-models", Models: [], Providers: ["openai"] },
      { ID: "3", Name: "no-providers", Models: ["fast"], Providers: [] },
      { ID: "4", Name: "empty-and-omitted", Models: [], Providers: null },
    ]),
  ).toEqual({
    "no-lists": "Grants nothing",
    "no-models": "Grants nothing",
    "no-providers": "Grants nothing",
    "empty-and-omitted": "Grants nothing",
  });
});

test("omitted, non-empty and revoked grant lists keep their display", () => {
  expect(
    grantCells([
      { ID: "1", Name: "inherits", Models: null, Providers: null },
      { ID: "2", Name: "models-only", Models: ["fast"], Providers: null },
      {
        ID: "3",
        Name: "many",
        Models: ["a", "b", "c"],
        Providers: ["openai"],
      },
      {
        ID: "4",
        Name: "gone",
        Models: [],
        Providers: [],
        RevokedAt: "2026-01-02T03:04:05Z",
      },
    ]),
  ).toEqual({
    inherits: "All aliases",
    "models-only": "Models: fast",
    many: "Models: aModels: bModels: c+1",
    gone: "—",
  });
});

test("model and provider grants with the same name keep their kinds distinct", () => {
  expect(
    grantCells([
      { ID: "1", Name: "same-name", Models: ["foo"], Providers: ["foo"] },
    ]),
  ).toEqual({ "same-name": "Models: fooProviders: foo" });
});
test("ephemeral child rows show the intersection with the parent grants", () => {
  expect(
    grantCells([
      {
        ID: "parent",
        Name: "parent",
        Models: ["blue"],
        Providers: ["openai"],
      },
      {
        ID: "inherits",
        Name: "inherits",
        ParentID: "parent",
        Models: null,
        Providers: null,
      },
      {
        ID: "intersects",
        Name: "intersects",
        ParentID: "parent",
        Models: ["blue", "red"],
        Providers: ["openai", "manual"],
      },
      {
        ID: "outside",
        Name: "outside",
        ParentID: "parent",
        Models: ["red"],
        Providers: null,
      },
    ]),
  ).toEqual({
    parent: "Models: blueProviders: openai",
    inherits: "Models: blueProviders: openai",
    intersects: "Models: blueProviders: openai",
    outside: "Grants nothing",
  });
});

test("an empty parent grant list grants nothing to either child", () => {
  expect(
    grantCells([
      { ID: "parent", Name: "parent", Models: [], Providers: null },
      {
        ID: "inherits",
        Name: "inherits",
        ParentID: "parent",
        Models: null,
        Providers: null,
      },
      {
        ID: "stale",
        Name: "stale",
        ParentID: "parent",
        Models: ["red"],
        Providers: null,
      },
    ]),
  ).toEqual({
    parent: "Grants nothing",
    inherits: "Grants nothing",
    stale: "Grants nothing",
  });
});

test("a refreshed parent grant change reflects on ephemeral key rows", async () => {
  let keys: Values[] = [
    {
      ID: "parent",
      Name: "Primary",
      Owner: "owner",
      Versions: [{ ID: "v1" }],
      Models: ["blue"],
      Providers: null,
    },
    {
      ID: "child-inherit",
      Name: "Child inherit",
      Owner: "owner",
      ParentID: "parent",
      Versions: [{ ID: "v1" }],
      Models: null,
      Providers: null,
    },
    {
      ID: "child-red",
      Name: "Child red",
      Owner: "owner",
      ParentID: "parent",
      Versions: [{ ID: "v1" }],
      Models: ["red"],
      Providers: null,
    },
  ];
  const calls: string[] = [];
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body)) as { action: string };
    calls.push(action);
    const result =
      action === "identity.list"
        ? {
            Actor: "owner",
            InstallationOwner: true,
            Users: [{ ID: "owner", Email: "owner@example.org" }],
            Organizations: [],
            Teams: [],
            Workspaces: [{ ID: "w", Name: "Workspace one" }],
            Services: [],
            Bindings: [],
            Permissions: { w: ["view", "manage", "manage_keys"] },
          }
        : action === "key.list"
          ? keys
          : null;
    return Response.json({
      requestId: "request-1",
      resultJson: JSON.stringify(result),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/virtual-keys");
  render(<Console />);

  const grant = (id: string) =>
    within(
      screen
        .getByRole("button", { name: new RegExp(`^Inspect .* \\(${id}\\)$`) })
        .closest("tr")!,
    ).getAllByRole("cell")[2].textContent;

  await waitFor(() => expect(grant("parent")).toBe("Models: blue"));
  expect(grant("child-inherit")).toBe("Models: blue");
  expect(grant("child-red")).toBe("Grants nothing");

  keys = keys.map((key) =>
    key.ID === "parent" ? { ...key, Models: [] } : key,
  );
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await waitFor(() =>
    expect([
      grant("parent"),
      grant("child-inherit"),
      grant("child-red"),
    ]).toEqual(["Grants nothing", "Grants nothing", "Grants nothing"]),
  );
  expect(calls.filter((action) => action === "key.list")).toHaveLength(2);
});
