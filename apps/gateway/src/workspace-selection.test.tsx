// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, expect, rs, test } from "@rstest/core";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { restoreWorkspace } from "./operations";
import { Workspace } from "./workspace";

let workspaces: { ID: string; Name: string }[];
let calls: { action: string; workspace: string }[];
let delayIdentity: (() => Promise<void>) | undefined;

beforeEach(() => {
  workspaces = [
    { ID: "w", Name: "Default" },
    { ID: "w2", Name: "Alpha" },
  ];
  calls = [];
  delayIdentity = undefined;
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_url, init) => {
    const { action, workspace } = JSON.parse(String(init?.body));
    if (action === "identity.list") await delayIdentity?.();
    calls.push({ action, workspace });
    return Response.json({
      resultJson: JSON.stringify(
        action === "identity.list"
          ? {
              Actor: "alice",
              Workspaces: workspaces,
              Permissions: { w: ["view"], w2: ["view"] },
            }
          : [],
      ),
    });
  });
});

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.pathname);
  rs.restoreAllMocks();
});

// The sign-in reply names the first workspace.
function open() {
  render(
    <Workspace
      session={{ ID: "s", Workspace: "w" }}
      onReset={rs.fn()}
      onSignOut={rs.fn()}
    />,
  );
}

const picker = () =>
  screen.getByRole("combobox", { name: "Workspace" }) as HTMLSelectElement;
const listed = () =>
  calls.filter((call) => call.action === "provider.list").at(-1)?.workspace;

test("a reload keeps the selected workspace", async () => {
  window.history.replaceState({ host: "kept" }, "", "#!/providers");
  open();
  await waitFor(() => expect(listed()).toBe("w"));
  fireEvent.change(picker(), { target: { value: "w2" } });
  await waitFor(() => expect(listed()).toBe("w2"));
  expect(window.history.state.host).toBe("kept");
  expect(window.location.hash).toBe("#!/providers");

  // A reload keeps the history entry and starts the console again.
  cleanup();
  calls = [];
  open();
  await waitFor(() => expect(listed()).toBe("w2"));
  expect(picker().value).toBe("w2");
  expect(calls.map((call) => call.workspace)).not.toContain("w");
});

test("Back keeps the last selection in an earlier entry", async () => {
  window.history.replaceState(null, "", "#!/providers");
  open();
  await waitFor(() => expect(listed()).toBe("w"));
  fireEvent.change(picker(), { target: { value: "w2" } });
  await waitFor(() => expect(listed()).toBe("w2"));

  // An entry that still holds the earlier selection.
  window.history.replaceState(
    { delinoGatewayWorkspace: "w" },
    "",
    "#!/aliases",
  );
  fireEvent(window, new PopStateEvent("popstate"));
  await screen.findByRole("heading", { name: "Aliases" });
  expect(restoreWorkspace(window)).toEqual({ ID: "w2", lost: false });
  expect(picker().value).toBe("w2");
});

test("a workspace that is gone asks for a new selection", async () => {
  window.history.replaceState(
    { delinoGatewayWorkspace: "removed" },
    "",
    "#!/providers",
  );
  open();
  await screen.findByRole("heading", { name: "Providers" });
  await screen.findByText(
    "The workspace that you selected is no longer available. Select another workspace to continue.",
  );
  expect(picker().value).toBe("");
  expect(calls.map((call) => call.action)).toEqual(["identity.list"]);

  // Refresh must not fall back to another workspace either.
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await screen.findByText(
    "The workspace that you selected is no longer available. Select another workspace to continue.",
  );
  expect(picker().value).toBe("");

  fireEvent.change(picker(), { target: { value: "w2" } });
  await waitFor(() => expect(listed()).toBe("w2"));
  expect(restoreWorkspace(window)).toEqual({ ID: "w2", lost: false });
  expect(
    screen.queryByRole("option", { name: "Select a workspace" }),
  ).toBeNull();
});
test("a refresh after a lost selection keeps the picker unselected", async () => {
  window.history.replaceState(null, "", "#!/providers");
  open();
  await waitFor(() => expect(listed()).toBe("w"));
  expect(picker().value).toBe("w");

  // The next directory reply no longer lists the selected workspace.
  workspaces = [{ ID: "w2", Name: "Alpha" }];
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await screen.findByText(
    "The workspace that you selected is no longer available. Select another workspace to continue.",
  );
  expect(picker().value).toBe("");

  let release!: () => void;
  delayIdentity = () =>
    new Promise<void>((resolve) => {
      release = resolve;
    });
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await screen.findByText("Loading Providers…");
  expect(picker().value).toBe("");
  expect(picker().options[picker().selectedIndex]?.textContent).toBe(
    "Select a workspace",
  );
  release();

  await waitFor(() =>
    expect(screen.queryByText("Loading Providers…")).toBeNull(),
  );
  expect(picker().value).toBe("");
  expect(picker().options[picker().selectedIndex]?.textContent).toBe(
    "Select a workspace",
  );
});

test("a workspace that returns to the directory waits for an explicit choice", async () => {
  window.history.replaceState(null, "", "#!/providers");
  open();
  await waitFor(() => expect(listed()).toBe("w"));
  fireEvent.change(picker(), { target: { value: "w2" } });
  await waitFor(() => expect(listed()).toBe("w2"));

  // The directory stops listing the selected workspace.
  workspaces = [{ ID: "w", Name: "Default" }];
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await screen.findByText(
    "The workspace that you selected is no longer available. Select another workspace to continue.",
  );
  expect(picker().value).toBe("");

  // A second refresh with only the other workspace keeps the picker empty.
  const firstLostIdentity = calls.filter(
    (call) => call.action === "identity.list",
  ).length;
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await waitFor(() =>
    expect(
      calls.filter((call) => call.action === "identity.list"),
    ).toHaveLength(firstLostIdentity + 1),
  );
  await waitFor(() =>
    expect(screen.queryByText("Loading Providers…")).toBeNull(),
  );
  expect(picker().value).toBe("");

  // A later directory that lists both workspaces must not restore w2 alone.
  workspaces = [
    { ID: "w", Name: "Default" },
    { ID: "w2", Name: "Alpha" },
  ];
  let release!: () => void;
  delayIdentity = () =>
    new Promise<void>((resolve) => {
      release = resolve;
    });
  const providerCalls = calls.filter(
    (call) => call.action === "provider.list",
  ).length;
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await screen.findByText("Loading Providers…");
  release();
  await waitFor(() =>
    expect(screen.queryByText("Loading Providers…")).toBeNull(),
  );
  delayIdentity = undefined;
  expect(picker().value).toBe("");
  expect(picker().options[picker().selectedIndex]?.textContent).toBe(
    "Select a workspace",
  );
  expect(calls.filter((call) => call.action === "provider.list")).toHaveLength(
    providerCalls,
  );

  // An explicit choice resumes workspace requests for the chosen workspace.
  fireEvent.change(picker(), { target: { value: "w" } });
  await waitFor(() => expect(listed()).toBe("w"));
});

test("choosing a workspace before the lost one returns keeps that choice", async () => {
  window.history.replaceState(null, "", "#!/providers");
  open();
  await waitFor(() => expect(listed()).toBe("w"));
  fireEvent.change(picker(), { target: { value: "w2" } });
  await waitFor(() => expect(listed()).toBe("w2"));

  workspaces = [{ ID: "w", Name: "Default" }];
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await screen.findByText(
    "The workspace that you selected is no longer available. Select another workspace to continue.",
  );
  fireEvent.change(picker(), { target: { value: "w" } });
  await waitFor(() => expect(listed()).toBe("w"));

  workspaces = [
    { ID: "w", Name: "Default" },
    { ID: "w2", Name: "Alpha" },
  ];
  const providerCalls = calls.filter(
    (call) => call.action === "provider.list",
  ).length;
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await waitFor(() =>
    expect(
      calls.filter((call) => call.action === "provider.list"),
    ).toHaveLength(providerCalls + 1),
  );
  expect(picker().value).toBe("w");
  expect(listed()).toBe("w");
});

test("the picker distinguishes its unselected prompt from a workspace with that name", async () => {
  window.history.replaceState(null, "", "#!/access");
  open();
  await screen.findByRole("heading", { name: "Access" });
  await waitFor(() =>
    expect(
      calls.filter((call) => call.action === "identity.list").at(-1)?.workspace,
    ).toBe("w"),
  );

  // The selected workspace leaves. Another workspace has the same name as the
  // unselected prompt, and one has an ordinary name.
  workspaces = [
    { ID: "w2", Name: "Select a workspace" },
    { ID: "w3", Name: "Reserve" },
  ];

  const selectedLabel = () =>
    picker().options[picker().selectedIndex]?.textContent;
  const optionLabels = () =>
    Array.from(picker().options).map((option) => option.textContent);
  const identityCount = calls.filter(
    (call) => call.action === "identity.list",
  ).length;
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await waitFor(() =>
    expect(
      calls.filter((call) => call.action === "identity.list"),
    ).toHaveLength(identityCount + 1),
  );
  await waitFor(() => expect(picker().options).toHaveLength(3));
  expect(picker().value).toBe("");
  expect(optionLabels()).toEqual([
    "Select a workspace",
    "Select a workspace · w2",
    "Reserve",
  ]);
  const unselected = selectedLabel();
  expect(unselected).toBe("Select a workspace");

  fireEvent.change(picker(), { target: { value: "w2" } });
  await waitFor(() =>
    expect(
      calls.filter((call) => call.action === "identity.list").at(-1)?.workspace,
    ).toBe("w2"),
  );
  await waitFor(() =>
    expect(picker().options[picker().selectedIndex]?.textContent).toBe(
      "Select a workspace · w2",
    ),
  );
  expect(picker().value).toBe("w2");
  expect(selectedLabel()).not.toBe(unselected);
  expect(optionLabels()).toEqual(["Select a workspace · w2", "Reserve"]);
});

test("a reload after a lost selection waits for an explicit choice", async () => {
  window.history.replaceState(null, "", "#!/providers");
  open();
  await waitFor(() => expect(listed()).toBe("w"));
  fireEvent.change(picker(), { target: { value: "w2" } });
  await waitFor(() => expect(listed()).toBe("w2"));

  workspaces = [{ ID: "w", Name: "Default" }];
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  await screen.findByText(
    "The workspace that you selected is no longer available. Select another workspace to continue.",
  );
  expect(restoreWorkspace(window)).toEqual({ ID: "", lost: true });

  // A reload again lists both workspaces, including the sign-in workspace.
  workspaces = [
    { ID: "w", Name: "Default" },
    { ID: "w2", Name: "Alpha" },
  ];
  cleanup();
  calls = [];
  open();
  await screen.findByText(
    "The workspace that you selected is no longer available. Select another workspace to continue.",
  );
  expect(picker().value).toBe("");
  expect(picker().options[picker().selectedIndex]?.textContent).toBe(
    "Select a workspace",
  );
  expect(calls.map((call) => call.action)).toEqual(["identity.list"]);
  expect(calls[0].workspace).toBe("");

  fireEvent.change(picker(), { target: { value: "w" } });
  await waitFor(() => expect(listed()).toBe("w"));
  expect(restoreWorkspace(window)).toEqual({ ID: "w", lost: false });
});
