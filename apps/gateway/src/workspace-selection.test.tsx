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
  expect(restoreWorkspace(window)).toBe("w2");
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
  expect(restoreWorkspace(window)).toBe("w2");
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
