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
import { Workspace } from "./workspace";

const directory = {
  Actor: "alice",
  Users: [{ ID: "alice" }],
  Organizations: [{ ID: "org-1", Name: "Acme" }],
  Teams: [
    { ID: "team-alpha", Name: "Alpha", Organization: "org-1" },
    { ID: "team-beta", Name: "Beta", Organization: "org-1" },
  ],
  Workspaces: [],
  Permissions: {
    "org-1": ["view", "manage", "manage_roles"],
    "team-alpha": ["view", "manage", "manage_roles"],
    "team-beta": ["view", "manage", "manage_roles"],
  },
};

function trackScroll() {
  const descriptor = Object.getOwnPropertyDescriptor(
    HTMLElement.prototype,
    "scrollIntoView",
  );
  const scrolled: {
    target: HTMLElement;
    options?: ScrollIntoViewOptions;
  }[] = [];
  Object.defineProperty(HTMLElement.prototype, "scrollIntoView", {
    configurable: true,
    value: function (this: HTMLElement, options?: ScrollIntoViewOptions) {
      scrolled.push({ target: this, options });
    },
  });
  return {
    scrolled,
    restore() {
      if (descriptor) {
        Object.defineProperty(
          HTMLElement.prototype,
          "scrollIntoView",
          descriptor,
        );
      } else {
        Reflect.deleteProperty(HTMLElement.prototype, "scrollIntoView");
      }
    },
  };
}

async function openWorkspaceForm(workspaceCreate: () => Promise<Response>) {
  const calls: string[] = [];
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_url, init) => {
    const { action } = JSON.parse(String(init?.body));
    calls.push(action);
    if (action === "workspace.create") return workspaceCreate();
    return Response.json({
      requestId: "identity-request",
      resultJson: JSON.stringify(directory),
    });
  });
  window.history.replaceState(null, "", "#!/access/scopes");
  render(
    <Workspace session={{ ID: "s" }} onReset={rs.fn()} onSignOut={rs.fn()} />,
  );
  fireEvent.click(
    await screen.findByRole("button", { name: "+ Workspace for Alpha" }),
  );
  const dialogNode = screen.getByRole("dialog", { name: "Create workspace" });
  const dialog = within(dialogNode);
  const name = dialog.getByLabelText<HTMLInputElement>("Name");
  await waitFor(() => expect(document.activeElement).toBe(name));
  return { dialog, dialogNode, name, calls };
}

function submitFrom(field: HTMLElement) {
  field.focus();
  fireEvent.submit(field.closest("form")!);
}

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.pathname);
  rs.restoreAllMocks();
});

test("workspace creation keeps pending and unavailable feedback in view from the Name field", async () => {
  let release!: (response: Response) => void;
  // Workaround: the gateway tsconfig lib is ES2023, which lacks Promise.withResolvers.
  const pending = new Promise<Response>((resolve) => {
    release = resolve;
  });
  const { dialog, name, calls } = await openWorkspaceForm(() => pending);
  const tracking = trackScroll();
  try {
    fireEvent.change(name, { target: { value: "Study" } });
    submitFrom(name);

    const status = await dialog.findByRole("status");
    expect(status.textContent).toBe("Waiting for a response…");
    expect(tracking.scrolled).toContainEqual({
      target: status,
      options: { block: "nearest" },
    });
    expect(name.value).toBe("Study");
    expect(name.readOnly).toBe(true);

    release(
      Response.json(
        { code: "unavailable", message: "state_unavailable" },
        { status: 503, headers: { "X-Request-ID": "workspace-request-1" } },
      ),
    );
    const alert = await dialog.findByRole("alert");
    expect(alert.textContent).toContain(
      "Could not verify the result. Check your connection and the current state before retrying.",
    );
    expect(alert.textContent).toContain("Request ID workspace-request-1");
    expect(tracking.scrolled).toContainEqual({
      target: alert,
      options: { block: "nearest" },
    });
    expect(name.value).toBe("Study");
    expect(name.readOnly).toBe(false);
    expect(calls).toContain("workspace.create");
  } finally {
    tracking.restore();
  }
});

test("a spaces-only name keeps its validation warning in view and preserves the draft", async () => {
  let requests = 0;
  const { dialog, name, calls } = await openWorkspaceForm(async () => {
    requests += 1;
    return Response.json({ resultJson: JSON.stringify({ ID: "unexpected" }) });
  });
  const tracking = trackScroll();
  try {
    fireEvent.change(name, { target: { value: "   " } });
    submitFrom(name);

    const alert = await dialog.findByRole("alert");
    expect(alert.textContent).toBe("Check Name.");
    expect(tracking.scrolled).toContainEqual({
      target: alert,
      options: { block: "nearest" },
    });
    expect(document.activeElement).toBe(name);
    expect(name.value).toBe("   ");
    expect(requests).toBe(0);
    expect(calls).not.toContain("workspace.create");
  } finally {
    tracking.restore();
  }
});

test("a field-specific name rejection stays in view with the draft and request ID", async () => {
  const { dialog, name } = await openWorkspaceForm(async () =>
    Response.json(
      {
        code: "invalid_argument",
        requestId: "name-request-1",
        details: [
          {
            debug: {
              field: "/Name",
              message: "The name must have 1 to 128 bytes.",
            },
          },
        ],
      },
      { status: 400 },
    ),
  );
  const tracking = trackScroll();
  try {
    const draft = "a".repeat(129);
    fireEvent.change(name, { target: { value: draft } });
    submitFrom(name);

    const alert = await dialog.findByRole("alert");
    expect(alert.textContent).toBe(
      "The name must have 1 to 128 bytes. (/Name) Request ID name-request-1",
    );
    expect(tracking.scrolled).toContainEqual({
      target: alert,
      options: { block: "nearest" },
    });
    expect(document.activeElement).toBe(name);
    expect(name.value).toBe(draft);
    expect(dialog.getByText(/Request ID name-request-1/)).toBeTruthy();
  } finally {
    tracking.restore();
  }
});
