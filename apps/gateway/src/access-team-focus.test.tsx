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
import type { Directory } from "./operations";
import { Workspace } from "./workspace";

const base = {
  Actor: "alice",
  Users: [{ ID: "alice" }],
  Organizations: [{ ID: "org-1", Name: "Acme" }],
};

const initial: Record<"empty" | "populated", Directory> = {
  empty: {
    ...base,
    Teams: [],
    Workspaces: [],
    Permissions: {
      "org-1": ["view", "manage", "manage_roles"],
    },
  },
  populated: {
    ...base,
    Teams: [{ ID: "team-1", Name: "Existing", Organization: "org-1" }],
    Workspaces: [{ ID: "w-existing", Name: "Default", Team: "team-1" }],
    Permissions: {
      "org-1": ["view", "manage", "manage_roles"],
      "team-1": ["view", "manage", "manage_roles"],
      "w-existing": ["view"],
    },
  },
};

const refreshed: Record<"empty" | "populated", Directory> = {
  empty: {
    ...base,
    Teams: [{ ID: "team-study", Name: "Study", Organization: "org-1" }],
    Workspaces: [{ ID: "w-study", Name: "Default", Team: "team-study" }],
    Permissions: {
      "org-1": ["view", "manage", "manage_roles"],
      "team-study": ["view", "manage", "manage_roles"],
      "w-study": ["view"],
    },
  },
  populated: {
    ...base,
    Teams: [
      { ID: "team-1", Name: "Existing", Organization: "org-1" },
      { ID: "team-study", Name: "Study", Organization: "org-1" },
    ],
    Workspaces: [
      { ID: "w-existing", Name: "Default", Team: "team-1" },
      { ID: "w-study", Name: "Default", Team: "team-study" },
    ],
    Permissions: {
      "org-1": ["view", "manage", "manage_roles"],
      "team-1": ["view", "manage", "manage_roles"],
      "team-study": ["view", "manage", "manage_roles"],
      "w-existing": ["view"],
      "w-study": ["view"],
    },
  },
};

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.pathname);
  rs.restoreAllMocks();
});

test.each([
  { kind: "empty", article: "an" },
  { kind: "populated", article: "a" },
] as const)(
  "closing a team creation result returns focus to the organization + Team action in $article $kind directory",
  async ({ kind }) => {
    let directory = initial[kind];
    rs.spyOn(globalThis, "fetch").mockImplementation(async (_url, init) => {
      const { action } = JSON.parse(String(init?.body));
      if (action === "identity.list") {
        return Response.json({
          requestId: "identity-request",
          resultJson: JSON.stringify(directory),
        });
      }
      if (action === "team.create") {
        directory = refreshed[kind];
        return Response.json({
          requestId: "team-request",
          resultJson: JSON.stringify({ ID: "team-study", Name: "Study" }),
        });
      }
      return Response.json({
        requestId: "other-request",
        resultJson: JSON.stringify([]),
      });
    });

    window.history.replaceState(null, "", "#!/access/scopes");
    render(
      <Workspace
        session={{ ID: "session" }}
        onReset={rs.fn()}
        onSignOut={rs.fn()}
      />,
    );

    const team = await screen.findByRole("button", { name: "+ Team" });
    // The page focuses its title in an effect that can still be pending when
    // the data shows. Let it run first, or it takes the focus back later.
    await waitFor(() =>
      expect(document.activeElement).toBe(document.getElementById("title")),
    );
    team.focus();
    expect(document.activeElement).toBe(team);
    fireEvent.click(team);

    const form = within(screen.getByRole("dialog", { name: "Create team" }));
    const name = form.getByLabelText<HTMLInputElement>("Name");
    fireEvent.change(name, { target: { value: "Study" } });
    fireEvent.submit(name.closest("form")!);

    await screen.findByText("Request ID team-request");
    await screen.findByRole("button", { name: "+ Workspace for Study" });

    const dialog = screen.getByRole<HTMLDialogElement>("dialog");
    const close = within(dialog).getByRole("button", { name: "Close" });
    expect(document.activeElement).toBe(close);

    // The browser closes a dialog on Escape after an unprevented cancel event.
    expect(fireEvent(dialog, new Event("cancel", { cancelable: true }))).toBe(
      true,
    );
    dialog.close();

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(document.activeElement).toBe(
      screen.getByRole("button", { name: "+ Team" }),
    );
  },
);
