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

const storedAlias: Values = {
  Name: "coding",
  LocalOnly: true,
  Strategy: "cost",
  Rules: [
    {
      Name: "code",
      Task: "code",
      Model: "small",
      Keywords: null,
      MinComplexity: 0,
    },
  ],
  Routes: ["small", "medium", "large"].map((Model, index) => ({
    Provider: "local",
    Key: "",
    Model,
    Context: 8192,
    Priority: index,
    KeyPriority: index,
  })),
};

afterEach(() => {
  cleanup();
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  rs.restoreAllMocks();
});

/** Signs in on Aliases and opens Edit for the three-route alias. */
async function openEdit(save: unknown = {}) {
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body));
    const results: Record<string, unknown> = {
      "identity.list": {
        Actor: "owner",
        Workspaces: [{ ID: "w", Name: "Workspace one" }],
        Permissions: { w: ["view", "manage"] },
      },
      "alias.list": [storedAlias],
      "alias.set": save,
    };
    const result = results[action];
    if (result instanceof Response) return result;
    return Response.json({ resultJson: JSON.stringify(result ?? []) });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/aliases");
  render(<Console />);
  await screen.findByRole("list", { name: "Routes for coding" });
  fireEvent.click(screen.getByRole("button", { name: "Edit coding" }));
  return within(screen.getByRole("dialog"));
}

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

/** Submits the form while a field inside it keeps keyboard focus. */
function submitFrom(field: HTMLElement) {
  field.focus();
  fireEvent.submit(field.closest("form")!);
}

test("a rule validation error after keyboard submission moves focus to the alert", async () => {
  const dialog = await openEdit();
  const tracking = trackScroll();
  try {
    const [primary] = dialog.getAllByLabelText(
      "Upstream model",
    ) as HTMLInputElement[];
    fireEvent.change(primary, { target: { value: "larger" } });
    submitFrom(primary);

    const alert = dialog.getByRole("alert");
    expect(alert.textContent).toBe(
      "Routing rule code prefers model small. Keep a route with that model.",
    );
    expect(document.activeElement).toBe(alert);
    const firstRoute = dialog.getAllByRole("group")[0];
    expect(
      alert.compareDocumentPosition(firstRoute) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
    expect(tracking.scrolled).toContainEqual({
      target: alert,
      options: { block: "nearest" },
    });
  } finally {
    tracking.restore();
  }
});

test("a features validation error after keyboard submission stays with its field and reveals the alert", async () => {
  const dialog = await openEdit();
  const tracking = trackScroll();
  try {
    const [features] = dialog.getAllByLabelText(
      "Features, comma-separated (optional)",
    ) as HTMLInputElement[];
    fireEvent.change(features, { target: { value: "tools," } });
    submitFrom(features);

    const alert = dialog.getByRole("alert");
    expect(alert.textContent).toBe(
      "Remove empty entries from Features in route 1.",
    );
    expect(document.activeElement).toBe(features);
    expect(features.getAttribute("aria-invalid")).toBe("true");
    expect(features.getAttribute("aria-describedby")).toBe(alert.id);
    expect(alert.closest("fieldset")).toBe(dialog.getAllByRole("group")[0]);
    expect(
      features.compareDocumentPosition(alert) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
    expect(tracking.scrolled).toContainEqual({
      target: alert,
      options: { block: "nearest" },
    });
  } finally {
    tracking.restore();
  }
});

test("a rejected server alias submission reveals its alert", async () => {
  const dialog = await openEdit(
    Response.json(
      {
        code: "invalid_argument",
        requestId: "req-invalid-alias",
        details: [
          {
            debug: {
              field: "/Routes/0/Features",
              message: "This feature is unavailable.",
            },
          },
        ],
      },
      { status: 400 },
    ),
  );
  const tracking = trackScroll();
  try {
    const [features] = dialog.getAllByLabelText(
      "Features, comma-separated (optional)",
    ) as HTMLInputElement[];
    submitFrom(features);

    const alert = await dialog.findByRole("alert");
    expect(alert.textContent).toBe(
      "This feature is unavailable. (/Routes/0/Features) Request ID req-invalid-alias",
    );
    await waitFor(() => expect(document.activeElement).toBe(alert));
    expect(tracking.scrolled).toContainEqual({
      target: alert,
      options: { block: "nearest" },
    });
  } finally {
    tracking.restore();
  }
});
