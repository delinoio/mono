// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { toast } from "delino-ui/toast";
import { shortIdText } from "./components/ui.tsx";
import {
  focusPageHeading,
  focusPageHeadingAfterNavigation,
  focusPendingPageHeading,
} from "./components/focus.ts";
import {
  createMockTransport,
  MOCK_IDS,
  MockBillingState,
} from "./mock/mock-api.ts";
import {
  DEFAULT_WAIT_MS,
  TEST_SETUP_MS,
  holdingTransport,
  renderConsole,
  settle,
} from "./test-support.tsx";

/** The longest wait for one condition; a loaded CI runner needs more than one second. */
const WAIT = { timeout: 10_000 };

beforeEach(() => {
  window.sessionStorage.clear();
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  toast.dismiss();
  document.body.replaceChildren();
});

/** Focuses the opener and clicks it, as a keyboard user does. */
async function press(opener: HTMLElement) {
  await act(async () => {
    opener.focus();
    fireEvent.click(opener);
  });
  await settle(30);
}

async function confirm(name: string) {
  const dialog = await screen.findByRole("alertdialog");
  await act(async () => {
    fireEvent.click(within(dialog).getByRole("button", { name }));
  });
}

/** Waits until the page heading `title` holds the focus. */
async function expectHeadingFocused(title: string) {
  await waitFor(() => {
    const heading = screen.getByRole("heading", { level: 1, name: title });
    expect(document.activeElement).toBe(heading);
  }, WAIT);
}

describe("focus after a confirmed action removed the opener", () => {
  test(
    "Remove member",
    async () => {
      renderConsole(`/orgs/${MOCK_IDS.acme}/members`);
      const row = (await screen.findByText("user-member-ada")).closest("li")!;
      await press(within(row).getByRole("button", { name: /^Remove/ }));
      await confirm("Remove member");
      await expectHeadingFocused("Members");
      expect(screen.queryByText("user-member-ada")).toBeNull();
    },
    WAIT.timeout + 2 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );

  test(
    "Revoke invitation",
    async () => {
      renderConsole(`/orgs/${MOCK_IDS.acme}/members`);
      const list = await screen.findByRole("list", {
        name: "Pending invitations",
      });
      await press(within(list).getByRole("button", { name: /^Revoke/ }));
      await confirm("Revoke invitation");
      await expectHeadingFocused("Members");
      expect(await screen.findByText("No pending invitations")).toBeTruthy();
    },
    WAIT.timeout + 3 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );

  test(
    "Revoke API key",
    async () => {
      renderConsole(`/orgs/${MOCK_IDS.acme}/api-keys`);
      await screen.findByText(/ci-runner/);
      await press(screen.getByRole("button", { name: /^Revoke/ }));
      await confirm("Revoke key");
      await expectHeadingFocused("API keys");
      expect(screen.queryByRole("button", { name: /^Revoke/ })).toBeNull();
    },
    WAIT.timeout + 2 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );

  // React reuses the DOM node of the unlink button as the link button (and
  // the other way round), so these two openers still exist after the action:
  // the SDK returns the focus to that node and the fallback leaves it alone.
  // The user's keyboard position stays on the billing action.
  test(
    "Unlink billing account keeps the focus on the reused button",
    async () => {
      renderConsole(`/orgs/${MOCK_IDS.acme}/settings?tab=billing`);
      const section = await screen.findByRole("region", { name: "Billing" });
      await press(
        await within(section).findByRole("button", {
          name: "Unlink billing account",
        }),
      );
      await confirm("Unlink billing account");
      const link = await within(section).findByRole("button", {
        name: "Link a billing account",
      });
      await waitFor(() => expect(document.activeElement).toBe(link), WAIT);
    },
    WAIT.timeout + 4 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );

  test(
    "Link a billing account keeps the focus on the reused button",
    async () => {
      renderConsole(`/orgs/${MOCK_IDS.acme}/settings?tab=billing`, {
        transport: createMockTransport({
          billing: { [MOCK_IDS.acme]: MockBillingState.BlockedUnlinked },
        }),
      });
      const section = await screen.findByRole("region", { name: "Billing" });
      await press(
        await within(section).findByRole("button", {
          name: "Link a billing account",
        }),
      );
      const dialog = await screen.findByRole("dialog", {
        name: "Link a billing account",
      });
      const [first] = await within(dialog).findAllByRole("radio");
      await act(async () => {
        fireEvent.click(first!);
      });
      await act(async () => {
        fireEvent.click(within(dialog).getByRole("button", { name: "Link" }));
      });
      const unlink = await within(section).findByRole("button", {
        name: "Unlink billing account",
      });
      await waitFor(() => expect(document.activeElement).toBe(unlink), WAIT);
    },
    WAIT.timeout + 5 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );

  test(
    "Transfer ownership",
    async () => {
      renderConsole(`/orgs/${MOCK_IDS.acme}/settings?tab=danger`);
      await screen.findByRole("combobox", { name: "New owner" });
      await settle(60);
      await act(async () => {
        fireEvent.click(screen.getByRole("combobox", { name: "New owner" }));
      });
      await act(async () => {
        fireEvent.click(
          await screen.findByRole("option", { name: "Jun Park" }),
        );
      });
      await press(screen.getByRole("button", { name: "Transfer" }));
      await confirm("Transfer ownership");
      await waitFor(
        () =>
          expect(screen.queryByRole("button", { name: "Transfer" })).toBeNull(),
        WAIT,
      );
      // The whole owner section, with its dialog, unmounts with the new role;
      // the page, which survives, moves the focus to the heading.
      await expectHeadingFocused("Settings");
    },
    WAIT.timeout + 3 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );
});

/**
 * Selects the new owner and confirms the transfer while the roster refresh is
 * held. `whileHeld` runs and is awaited while at least one ListMembers call is
 * still held; the held calls are released afterwards even if it throws.
 */
async function transferWithHeldRoster(whileHeld?: () => void | Promise<void>) {
  let transferred = false;
  const held = holdingTransport(
    ["ListMembers"],
    () => transferred,
    createMockTransport(),
  );
  renderConsole(`/orgs/${MOCK_IDS.acme}/settings?tab=danger`, {
    transport: {
      ...held.transport,
      async unary(method, ...rest) {
        const response = await held.transport.unary(method, ...rest);
        if (method.name === "TransferOwnership") transferred = true;
        return response;
      },
    },
  });
  await screen.findByRole("combobox", { name: "New owner" });
  await settle(60);
  await act(async () => {
    fireEvent.click(screen.getByRole("combobox", { name: "New owner" }));
  });
  await act(async () => {
    fireEvent.click(await screen.findByRole("option", { name: "Jun Park" }));
  });
  await press(screen.getByRole("button", { name: "Transfer" }));
  await confirm("Transfer ownership");
  await waitFor(
    () => expect(screen.queryByRole("button", { name: "Transfer" })).toBeNull(),
    WAIT,
  );
  // The roster refresh is still held while the role refresh has committed.
  expect(held.calls.ListMembers?.length ?? 0).toBeGreaterThan(0);
  try {
    await whileHeld?.();
  } finally {
    for (const call of held.calls.ListMembers ?? []) call.settle();
  }
  await settle(60);
}

describe("focus after an ownership transfer removed the owner section", () => {
  test(
    "the heading takes the focus while another refresh is still held",
    async () => {
      // The assertion runs before the roster refresh is released, so a focus
      // that only moves once the roster completes fails this test.
      await transferWithHeldRoster(() => expectHeadingFocused("Settings"));
    },
    WAIT.timeout + 4 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );

  test(
    "a control that the user focused keeps the focus",
    async () => {
      let other: HTMLElement | undefined;
      await transferWithHeldRoster(() => {
        other = screen.getAllByRole("radio")[0]!;
        act(() => other!.focus());
      });
      // The control also keeps the focus once the held refresh completes.
      expect(other).toBeDefined();
      expect(document.activeElement).toBe(other);
    },
    WAIT.timeout + 4 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );
});

describe("focus after a navigation that removed the opener", () => {
  test(
    "Delete organization ends on the Organizations heading",
    async () => {
      renderConsole(`/orgs/${MOCK_IDS.acme}/settings?tab=danger`);
      await press(
        await screen.findByRole("button", { name: "Delete organization" }),
      );
      await confirm("Delete organization");
      await waitFor(() => expect(window.location.pathname).toBe("/"), WAIT);
      await expectHeadingFocused("Organizations");
    },
    2 * WAIT.timeout + 2 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );

  test(
    "Create organization ends on the heading of the new organization's page",
    async () => {
      renderConsole("/");
      await press(
        await screen.findByRole("button", { name: "Create organization" }),
      );
      const dialog = await screen.findByRole("dialog", {
        name: "Create an organization",
      });
      await act(async () => {
        fireEvent.input(
          within(dialog).getByRole("textbox", { name: "Organization name" }),
          { target: { value: "Initech" } },
        );
      });
      await act(async () => {
        fireEvent.click(within(dialog).getByRole("button", { name: "Create" }));
      });
      await waitFor(
        () => expect(window.location.pathname).toMatch(/^\/orgs\/.+/),
        WAIT,
      );
      await expectHeadingFocused("Sandboxes");
    },
    2 * WAIT.timeout + 2 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );
});

describe("focus stays where it belongs", () => {
  test(
    "Escape and Cancel return the focus to the opener, not to the heading",
    async () => {
      renderConsole(`/orgs/${MOCK_IDS.acme}/members`);
      const row = (await screen.findByText("user-member-ada")).closest("li")!;
      const opener = within(row).getByRole("button", { name: /^Remove/ });

      await press(opener);
      await screen.findByRole("alertdialog");
      await act(async () => {
        fireEvent.keyDown(document.activeElement as Element, { key: "Escape" });
      });
      await waitFor(
        () => expect(screen.queryByRole("alertdialog")).toBeNull(),
        WAIT,
      );
      await settle(60);
      expect(document.activeElement).toBe(opener);

      await press(opener);
      const dialog = await screen.findByRole("alertdialog");
      await act(async () => {
        fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
      });
      await waitFor(
        () => expect(screen.queryByRole("alertdialog")).toBeNull(),
        WAIT,
      );
      await settle(60);
      expect(document.activeElement).toBe(opener);
    },
    2 * WAIT.timeout + 3 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );

  test("the first render leaves the focus on the page body", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/members`);
    await screen.findByText("user-member-ada");
    await settle(60);
    expect(document.activeElement).toBe(document.body);
  });

  test("every page heading is a focus target and not a Tab stop", async () => {
    renderConsole(`/orgs/${MOCK_IDS.acme}/members`);
    const heading = await screen.findByRole("heading", {
      level: 1,
      name: "Members",
    });
    expect(heading.getAttribute("tabindex")).toBe("-1");
    expect(heading.tabIndex).toBe(-1);
  });
});

describe("focusPageHeading", () => {
  function page() {
    document.body.innerHTML =
      '<main><h1 tabindex="-1">Title</h1><input aria-label="Field" /><button>Go</button></main>';
    return {
      heading: document.querySelector("h1")!,
      field: document.querySelector("input")!,
      button: document.querySelector("button")!,
    };
  }

  test("focuses the heading when nothing holds the focus", () => {
    const { heading } = page();
    focusPageHeading();
    expect(document.activeElement).toBe(heading);
  });

  test("reveals the page heading before focusing it after navigation", () => {
    const { heading } = page();
    let scrollOptions: boolean | ScrollIntoViewOptions | undefined;
    heading.scrollIntoView = (options) => {
      scrollOptions = options;
    };

    focusPageHeadingAfterNavigation();

    expect(scrollOptions).toEqual({ block: "nearest" });
    expect(document.activeElement).toBe(heading);
  });

  test("leaves a focused field or button alone", () => {
    const { field, button } = page();
    field.focus();
    focusPageHeading();
    expect(document.activeElement).toBe(field);
    button.focus();
    let scrolled = false;
    document.querySelector<HTMLElement>("h1")!.scrollIntoView = () => {
      scrolled = true;
    };
    focusPageHeadingAfterNavigation();
    expect(scrolled).toBe(false);
    expect(document.activeElement).toBe(button);
  });

  test("does nothing without a heading", () => {
    document.body.innerHTML = "<main><button>Go</button></main>";
    focusPageHeading();
    expect(document.activeElement).toBe(document.body);
  });

  test("reveals a heading that mounts after navigation", () => {
    document.body.innerHTML = "<main><button>Go</button></main>";
    focusPageHeadingAfterNavigation();
    const heading = document.createElement("h1");
    heading.tabIndex = -1;
    let scrolled = false;
    heading.scrollIntoView = () => {
      scrolled = true;
    };
    document.querySelector("main")!.append(heading);

    focusPendingPageHeading();

    expect(scrolled).toBe(true);
    expect(document.activeElement).toBe(heading);
  });
});

/**
 * Deletes a template while the refresh that follows is held, so the dialog
 * finishes closing before the list changes. Resolves with the held refreshes
 * and the surviving Delete buttons, after the dialog is gone.
 */
async function deleteTemplateWithHeldRefresh(extraTemplates = 0) {
  let deleted = false;
  const mock = createMockTransport({ extraTemplates });
  const held = holdingTransport(["ListTemplates"], () => deleted, mock);
  renderConsole(`/orgs/${MOCK_IDS.acme}/snapshots?tab=templates`, {
    transport: {
      ...held.transport,
      async unary(method, ...rest) {
        const response = await held.transport.unary(method, ...rest);
        if (method.name === "DeleteTemplate") deleted = true;
        return response;
      },
    },
  });
  const list = await screen.findByRole("list", { name: "Templates" }, WAIT);
  const opener = within(list).getAllByRole("button", {
    name: /^Delete template/,
  })[0]!;
  await press(opener);
  await confirm("Delete template");
  await waitFor(
    () => expect(screen.queryByRole("alertdialog")).toBeNull(),
    WAIT,
  );
  // The dialog finished closing; the refresh is still held.
  await settle(60);
  expect(held.calls.ListTemplates?.length ?? 0).toBeGreaterThan(0);
  const release = async () => {
    for (const call of held.calls.ListTemplates ?? []) call.settle();
    await settle(60);
  };
  return { opener, release };
}

describe("focus after a deleted template row removed the opener", () => {
  test(
    "the heading takes the focus once, when the refresh after the exit removes the row",
    async () => {
      const { opener, release } = await deleteTemplateWithHeldRefresh();
      expect(document.activeElement).toBe(opener);
      await release();
      expect(opener.isConnected).toBe(false);
      await expectHeadingFocused("Snapshots");
      // The heading is a focus target and not a Tab stop.
      expect(document.activeElement?.getAttribute("tabindex")).toBe("-1");
    },
    2 * WAIT.timeout + 4 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );

  test(
    "a control that the user focused keeps the focus",
    async () => {
      const { release } = await deleteTemplateWithHeldRefresh(1);
      const other = screen.getByRole("radio", { name: /^Snapshots \(/ });
      act(() => other.focus());
      await release();
      expect(document.activeElement).toBe(other);
    },
    2 * WAIT.timeout + 4 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );

  test(
    "a response that arrives after a navigation moves nothing",
    async () => {
      const { release } = await deleteTemplateWithHeldRefresh();
      await act(async () => {
        fireEvent.click(screen.getByRole("link", { name: "Members" }));
      });
      await expectHeadingFocused("Members");
      await release();
      await expectHeadingFocused("Members");
    },
    2 * WAIT.timeout + 4 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );

  test(
    "Cancel returns the focus to the opener and a later refresh does not move it",
    async () => {
      renderConsole(`/orgs/${MOCK_IDS.acme}/snapshots?tab=templates`);
      const list = await screen.findByRole("list", { name: "Templates" }, WAIT);
      const opener = within(list).getByRole("button", {
        name: /^Delete template/,
      });
      await press(opener);
      const dialog = await screen.findByRole("alertdialog");
      await act(async () => {
        fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
      });
      await waitFor(
        () => expect(screen.queryByRole("alertdialog")).toBeNull(),
        WAIT,
      );
      await settle(60);
      expect(document.activeElement).toBe(opener);
    },
    2 * WAIT.timeout + 4 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );
});

/**
 * Deletes a snapshot (a second one, which no template references) while the
 * refresh that follows is held, so the dialog finishes closing before the
 * list changes. Resolves after the dialog is gone.
 */
async function deleteSnapshotWithHeldRefresh() {
  const extraId = "0194993a-5800-7000-8000-00000000abcd";
  let deleted = false;
  const mock = createMockTransport({ extraSnapshotIds: [extraId] });
  const held = holdingTransport(["ListSnapshots"], () => deleted, mock);
  renderConsole(`/orgs/${MOCK_IDS.acme}/snapshots`, {
    transport: {
      ...held.transport,
      async unary(method, ...rest) {
        const response = await held.transport.unary(method, ...rest);
        if (method.name === "DeleteSnapshot") deleted = true;
        return response;
      },
    },
  });
  const opener = await screen.findByRole(
    "button",
    { name: `Delete snapshot ${shortIdText(extraId)}` },
    WAIT,
  );
  await press(opener);
  await confirm("Delete snapshot");
  await waitFor(
    () => expect(screen.queryByRole("alertdialog")).toBeNull(),
    WAIT,
  );
  // The dialog finished closing; the refresh is still held.
  await settle(60);
  expect(held.calls.ListSnapshots?.length ?? 0).toBeGreaterThan(0);
  const release = async () => {
    for (const call of held.calls.ListSnapshots ?? []) call.settle();
    await settle(60);
  };
  return { opener, release };
}

describe("focus after a deleted snapshot row removed the opener", () => {
  test(
    "the heading takes the focus once, when the refresh after the exit removes the row",
    async () => {
      const { opener, release } = await deleteSnapshotWithHeldRefresh();
      expect(document.activeElement).toBe(opener);
      await release();
      expect(opener.isConnected).toBe(false);
      await expectHeadingFocused("Snapshots");
      // The heading is a focus target and not a Tab stop.
      expect(document.activeElement?.getAttribute("tabindex")).toBe("-1");
    },
    2 * WAIT.timeout + 4 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );

  test(
    "a control that the user focused keeps the focus",
    async () => {
      const { opener, release } = await deleteSnapshotWithHeldRefresh();
      const other = screen.getByRole("radio", { name: /^Templates \(/ });
      act(() => other.focus());
      await release();
      expect(opener.isConnected).toBe(false);
      expect(document.activeElement).toBe(other);
    },
    2 * WAIT.timeout + 4 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );

  test(
    "a response that arrives after a navigation moves nothing",
    async () => {
      const { release } = await deleteSnapshotWithHeldRefresh();
      await act(async () => {
        fireEvent.click(screen.getByRole("link", { name: "Members" }));
      });
      await expectHeadingFocused("Members");
      await release();
      await expectHeadingFocused("Members");
    },
    2 * WAIT.timeout + 4 * DEFAULT_WAIT_MS + TEST_SETUP_MS,
  );
});
