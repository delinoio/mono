// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { afterEach, beforeEach, expect, rs, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { type Host, setHost, Workspace } from "./embed";

const directory = {
  Actor: "alice",
  Users: [{ ID: "alice", Email: "alice@example.org" }],
  Organizations: [{ ID: "org-1", Name: "Default" }],
  Teams: [{ ID: "team-1", Name: "Default" }],
  Workspaces: [
    { ID: "w", Name: "Default" },
    { ID: "w2", Name: "Staging" },
  ],
  Permissions: {
    w: ["view", "use", "manage", "manage_keys", "manage_roles"],
    w2: ["view", "use", "manage", "manage_keys", "manage_roles"],
  },
};

const hostedActions = new Set([
  "identity.list",
  "provider.list",
  "provider.set",
  "credential.list",
  "model.list",
  "alias.list",
  "policy.get",
  "key.list",
  "usage.get",
  "usage.list",
  "request.list",
  "request.get",
  "playground",
  "shadow.compare",
]);

const originalMatchMedia = window.matchMedia;

function mockMatchMedia(matches: boolean) {
  const listeners = new Set<(event: MediaQueryListEvent) => void>();
  let current = matches;
  Object.defineProperty(window, "matchMedia", {
    configurable: true,
    writable: true,
    value: (query: string) => ({
      media: query,
      get matches() {
        return query.includes("900px") ? current : false;
      },
      onchange: null,
      addEventListener: (
        _type: string,
        listener: (event: MediaQueryListEvent) => void,
      ) => listeners.add(listener),
      removeEventListener: (
        _type: string,
        listener: (event: MediaQueryListEvent) => void,
      ) => listeners.delete(listener),
      addListener: (listener: (event: MediaQueryListEvent) => void) =>
        listeners.add(listener),
      removeListener: (listener: (event: MediaQueryListEvent) => void) =>
        listeners.delete(listener),
      dispatchEvent: () => true,
    }),
  });
  return {
    setMatches(next: boolean) {
      current = next;
      const event = {
        matches: next,
        media: "(max-width: 900px)",
      } as MediaQueryListEvent;
      for (const listener of listeners) listener(event);
    },
  };
}

function makeHost(overrides: Partial<Host> = {}): Host {
  return {
    origin: "https://api.example",
    token: async () => "access-token",
    actions: hostedActions,
    accountUrl: "https://accounts.example",
    installations: () => <h1 id="title">Managed installations</h1>,
    ...overrides,
  };
}

beforeEach(() => {
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_url, init) => {
    const { action } = JSON.parse(String(init?.body));
    return Response.json({
      resultJson: JSON.stringify(
        action === "identity.list"
          ? directory
          : action === "usage.get"
            ? { Requests: 3 }
            : [],
      ),
    });
  });
});

afterEach(() => {
  cleanup();
  setHost(undefined);
  window.history.replaceState(null, "", window.location.pathname);
  Object.defineProperty(window, "matchMedia", {
    configurable: true,
    writable: true,
    value: originalMatchMedia,
  });
  rs.restoreAllMocks();
});

test("embedded mode omits topbar, renders compact utility strip, and bridges mobile nav drawer", async () => {
  mockMatchMedia(true);
  setHost(makeHost({ organizationId: "org-1" }));

  const registerEvents: boolean[] = [];
  const stateEvents: boolean[] = [];
  const onRegister = (event: Event) =>
    registerEvents.push(
      (event as CustomEvent<{ active: boolean }>).detail.active,
    );
  const onState = (event: Event) =>
    stateEvents.push((event as CustomEvent<{ open: boolean }>).detail.open);
  window.addEventListener("delino:mobile-nav-register", onRegister);
  window.addEventListener("delino:mobile-nav-state", onState);

  try {
    const { unmount } = render(
      <Workspace
        session={{ ID: "hosted" }}
        onReset={rs.fn()}
        onSignOut={rs.fn()}
      />,
    );

    await screen.findByText("https://api.example/v1");

    // No duplicate sticky topbar, brand tag, account link, or sign-out button.
    expect(screen.queryByRole("banner")).toBeNull();
    expect(screen.queryByRole("link", { name: "Account" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Sign out" })).toBeNull();
    expect(screen.queryByRole("combobox", { name: "Language" })).toBeNull();

    const shell = document.getElementById("shell")!;
    expect(shell.classList.contains("gw-embedded")).toBe(true);

    // Compact utility strip sits inside main with workspace select, status, refresh.
    const bar = shell.querySelector(".gw-embedded-bar") as HTMLElement;
    expect(bar).toBeTruthy();
    expect(within(bar).getByLabelText("Workspace")).toBeTruthy();
    expect(within(bar).getByRole("status")).toBeTruthy();
    expect(within(bar).getByRole("button", { name: "Refresh" })).toBeTruthy();

    // Without a host bridge ready, embedded mode keeps a local mobile nav trigger.
    const localTrigger = within(bar).getByRole("button", {
      name: "Delino Gateway console",
    });
    expect(localTrigger.getAttribute("aria-expanded")).toBe("false");
    fireEvent.click(localTrigger);
    expect(localTrigger.getAttribute("aria-expanded")).toBe("true");
    const localDrawer = screen.getByRole("dialog", { name: "Workspace" });
    expect(
      within(localDrawer).getByRole("button", { name: "Installations" }),
    ).toBeTruthy();
    fireEvent.keyDown(window, { key: "Escape" });
    expect(screen.queryByRole("dialog", { name: "Workspace" })).toBeNull();
    expect(document.activeElement).toBe(localTrigger);

    // Desktop sidebar is omitted at <= 900px and host registration fired.
    expect(shell.querySelector("aside.app-sidebar")).toBeNull();
    expect(registerEvents).toEqual([true]);

    // Host-ready re-announces active state and hides the local fallback trigger.
    act(() => {
      window.dispatchEvent(new CustomEvent("delino:mobile-nav-host-ready"));
    });
    expect(registerEvents).toEqual([true, true]);
    expect(
      within(bar).queryByRole("button", { name: "Delino Gateway console" }),
    ).toBeNull();

    // Host toggle opens the grouped slide-in navigation drawer.
    act(() => {
      window.dispatchEvent(new CustomEvent("delino:mobile-nav-toggle"));
    });
    const drawer = screen.getByRole("dialog", { name: "Workspace" });
    expect(stateEvents.at(-1)).toBe(true);
    expect(within(drawer).getByText("Routing")).toBeTruthy();
    expect(within(drawer).getByText("Access & Policy")).toBeTruthy();
    expect(within(drawer).getByText("Observability")).toBeTruthy();
    expect(within(drawer).getByText("Administration")).toBeTruthy();

    // Navigating from the drawer switches pages and closes the drawer.
    fireEvent.click(
      within(drawer).getByRole("button", { name: "Provider keys" }),
    );
    expect(screen.queryByRole("dialog", { name: "Workspace" })).toBeNull();
    expect(stateEvents.at(-1)).toBe(false);
    expect(window.location.hash).toBe("#!/provider-keys");

    // Toggle again and close with Escape.
    act(() => {
      window.dispatchEvent(new CustomEvent("delino:mobile-nav-toggle"));
    });
    expect(screen.getByRole("dialog", { name: "Workspace" })).toBeTruthy();
    fireEvent.keyDown(window, { key: "Escape" });
    expect(screen.queryByRole("dialog", { name: "Workspace" })).toBeNull();
    expect(stateEvents.at(-1)).toBe(false);

    unmount();
    expect(registerEvents.at(-1)).toBe(false);
  } finally {
    window.removeEventListener("delino:mobile-nav-register", onRegister);
    window.removeEventListener("delino:mobile-nav-state", onState);
  }
});

test("embedded mode hides local mobile trigger when host acknowledges registration synchronously", async () => {
  mockMatchMedia(true);
  setHost(makeHost({ organizationId: "org-1" }));

  const onRegister = (event: Event) => {
    if ((event as CustomEvent<{ active: boolean }>).detail.active) {
      event.preventDefault();
    }
  };
  window.addEventListener("delino:mobile-nav-register", onRegister);

  try {
    render(
      <Workspace
        session={{ ID: "hosted" }}
        onReset={rs.fn()}
        onSignOut={rs.fn()}
      />,
    );
    await screen.findByText("https://api.example/v1");
    const bar = document.querySelector(".gw-embedded-bar") as HTMLElement;
    expect(
      within(bar).queryByRole("button", { name: "Delino Gateway console" }),
    ).toBeNull();
  } finally {
    window.removeEventListener("delino:mobile-nav-register", onRegister);
  }
});

test("closing the drawer returns focus to the trigger of the host", async () => {
  mockMatchMedia(true);
  setHost(makeHost({ organizationId: "org-1" }));
  const hostTrigger = document.createElement("button");
  document.body.append(hostTrigger);
  const onRegister = (event: Event) => {
    if ((event as CustomEvent<{ active: boolean }>).detail.active)
      event.preventDefault();
  };
  window.addEventListener("delino:mobile-nav-register", onRegister);

  try {
    render(
      <Workspace
        session={{ ID: "hosted" }}
        onReset={rs.fn()}
        onSignOut={rs.fn()}
      />,
    );
    await screen.findByText("https://api.example/v1");
    // The page focuses its title in an effect that can still be pending when
    // the data shows. Let it run first, or it takes the focus back later.
    await waitFor(() =>
      expect(document.activeElement).toBe(document.getElementById("title")),
    );
    hostTrigger.focus();
    act(() => {
      window.dispatchEvent(new CustomEvent("delino:mobile-nav-toggle"));
    });
    fireEvent.keyDown(window, { key: "Escape" });
    expect(screen.queryByRole("dialog", { name: "Workspace" })).toBeNull();
    expect(document.activeElement).toBe(hostTrigger);
  } finally {
    window.removeEventListener("delino:mobile-nav-register", onRegister);
    hostTrigger.remove();
  }
});

test("embedded mode keeps focus in a host menu while the page mounts and loads", async () => {
  setHost(makeHost({ organizationId: "org-1" }));
  const menu = document.createElement("div");
  menu.setAttribute("role", "menu");
  const item = document.createElement("button");
  item.setAttribute("role", "menuitem");
  item.textContent = "Organization settings";
  menu.append(item);
  document.body.append(menu);
  try {
    item.focus();
    render(
      <Workspace
        session={{ ID: "hosted" }}
        onReset={rs.fn()}
        onSignOut={rs.fn()}
      />,
    );
    await screen.findByText("https://api.example/v1");
    expect(document.activeElement).toBe(item);
  } finally {
    menu.remove();
  }
});

test("standalone mode keeps topbar and opens grouped mobile drawer at <= 900px", async () => {
  const media = mockMatchMedia(true);
  render(
    <Workspace
      session={{ ID: "local" }}
      onReset={rs.fn()}
      onSignOut={rs.fn()}
    />,
  );

  await screen.findByRole("heading", { name: "Overview" });
  const topbar = screen.getByRole("banner");
  const trigger = within(topbar).getByRole("button", {
    name: "Delino Gateway console",
  });
  expect(trigger.getAttribute("aria-expanded")).toBe("false");
  expect(document.querySelector("aside.app-sidebar")).toBeNull();

  fireEvent.click(trigger);
  expect(trigger.getAttribute("aria-expanded")).toBe("true");
  const drawer = screen.getByRole("dialog", { name: "Workspace" });
  expect(within(drawer).getByText("Routing")).toBeTruthy();
  expect(within(drawer).getByText("Administration")).toBeTruthy();

  // Resizing back to desktop closes the drawer and restores the sticky sidebar.
  act(() => media.setMatches(false));
  expect(screen.queryByRole("dialog", { name: "Workspace" })).toBeNull();
  expect(document.querySelector("aside.app-sidebar")).toBeTruthy();
  expect(document.activeElement).toBe(
    within(screen.getByRole("navigation", { name: "Workspace" })).getByRole(
      "button",
      { name: "Overview" },
    ),
  );
});

test("browser Back closes the mobile drawer before showing the restored Usage tab", async () => {
  mockMatchMedia(true);
  window.history.replaceState(null, "", "#!/usage");
  render(
    <Workspace
      session={{ ID: "local" }}
      onReset={rs.fn()}
      onSignOut={rs.fn()}
    />,
  );

  await screen.findByRole("heading", { name: "Usage" });
  fireEvent.click(screen.getByRole("tab", { name: /Usage records/ }));
  expect(window.location.hash).toBe("#!/usage/records");

  const topbar = screen.getByRole("banner");
  fireEvent.click(
    within(topbar).getByRole("button", { name: "Delino Gateway console" }),
  );
  const drawer = screen.getByRole("dialog", { name: "Workspace" });
  const closeButton = within(drawer).getByRole("button", { name: "Close" });
  expect(document.activeElement).toBe(closeButton);

  act(() => {
    window.history.replaceState(window.history.state, "", "#!/usage");
    window.dispatchEvent(new PopStateEvent("popstate"));
  });

  expect(window.location.hash).toBe("#!/usage");
  expect(screen.queryByRole("dialog", { name: "Workspace" })).toBeNull();
  expect(
    screen
      .getByRole("tab", { name: "Breakdown" })
      .getAttribute("aria-selected"),
  ).toBe("true");
});

test("reselecting the active page in the mobile drawer restores focus to the trigger", async () => {
  mockMatchMedia(true);
  window.history.replaceState(null, "", "#!/access");
  render(
    <Workspace
      session={{ ID: "local" }}
      onReset={rs.fn()}
      onSignOut={rs.fn()}
    />,
  );

  await screen.findByRole("heading", { name: "Access" });
  await waitFor(() =>
    expect(document.activeElement).toBe(document.getElementById("title")),
  );
  const topbar = screen.getByRole("banner");
  const trigger = within(topbar).getByRole("button", {
    name: "Delino Gateway console",
  });
  trigger.focus();
  fireEvent.click(trigger);
  const drawer = screen.getByRole("dialog", { name: "Workspace" });
  fireEvent.click(within(drawer).getByRole("button", { name: "Access" }));

  await waitFor(() =>
    expect(screen.queryByRole("dialog", { name: "Workspace" })).toBeNull(),
  );
  expect(window.location.hash).toBe("#!/access");
  expect(document.activeElement).toBe(trigger);
});

test("widening the viewport from an open embedded drawer focuses the active desktop navigation item", async () => {
  const media = mockMatchMedia(true);
  setHost(makeHost({ organizationId: "org-1" }));
  render(
    <Workspace
      session={{ ID: "hosted" }}
      onReset={rs.fn()}
      onSignOut={rs.fn()}
    />,
  );

  await screen.findByRole("heading", { name: "Overview" });
  act(() => {
    window.dispatchEvent(new CustomEvent("delino:mobile-nav-toggle"));
  });
  const drawer = screen.getByRole("dialog", { name: "Workspace" });
  const closeButton = within(drawer).getByRole("button", { name: "Close" });
  closeButton.focus();
  expect(document.activeElement).toBe(closeButton);

  act(() => media.setMatches(false));

  expect(screen.queryByRole("dialog", { name: "Workspace" })).toBeNull();
  expect(document.activeElement).toBe(
    within(screen.getByRole("navigation", { name: "Workspace" })).getByRole(
      "button",
      { name: "Overview" },
    ),
  );
});

test("mobile navigation drawer uses a modal dialog and traps keyboard focus", async () => {
  mockMatchMedia(true);
  render(
    <Workspace
      session={{ ID: "local" }}
      onReset={rs.fn()}
      onSignOut={rs.fn()}
    />,
  );

  await screen.findByRole("heading", { name: "Overview" });
  const topbar = screen.getByRole("banner");
  const trigger = within(topbar).getByRole("button", {
    name: "Delino Gateway console",
  });
  const refreshButton = within(topbar).getByRole("button", { name: "Refresh" });

  trigger.focus();
  fireEvent.click(trigger);

  const drawer = screen.getByRole("dialog", {
    name: "Workspace",
  }) as HTMLDialogElement;
  expect(drawer.tagName).toBe("DIALOG");
  expect(drawer.open).toBe(true);
  expect(drawer.getAttribute("aria-modal")).toBe("true");

  const buttons = within(drawer).getAllByRole("button");
  const closeButton = buttons[0];
  const lastNavButton = buttons[buttons.length - 1];
  expect(document.activeElement).toBe(closeButton);

  // Shift+Tab on the first focusable control wraps to the last nav item.
  fireEvent.keyDown(window, { key: "Tab", shiftKey: true });
  expect(document.activeElement).toBe(lastNavButton);

  // Tab on the last focusable control wraps back to the close button.
  fireEvent.keyDown(window, { key: "Tab" });
  expect(document.activeElement).toBe(closeButton);

  // Focus moving outside the drawer while open is redirected back inside.
  fireEvent.focusIn(refreshButton);
  expect(document.activeElement).toBe(closeButton);

  // Clicking the dialog backdrop closes the drawer and restores trigger focus.
  fireEvent.click(drawer);
  expect(screen.queryByRole("dialog", { name: "Workspace" })).toBeNull();
  expect(document.activeElement).toBe(trigger);
});

test("console.css isolates element rules so none leak outside Gateway shells", () => {
  const css = readFileSync(new URL("./console.css", import.meta.url), "utf8");
  const stripped = css.replace(/\/\*[\s\S]*?\*\//g, "");

  // :root must only define custom properties and color-scheme, not page-wide font/color/background.
  const rootBlocks = [...stripped.matchAll(/:root\s*\{([^}]*)\}/g)].map(
    (match) => match[1],
  );
  for (const block of rootBlocks) {
    expect(block).not.toMatch(/\b(font-family|background|line-height)\s*:/);
    expect(block).not.toMatch(/(^|[;\s])color\s*:/);
  }

  function splitTopLevelCommas(str: string) {
    const out: string[] = [];
    let depth = 0;
    let current = "";
    for (const ch of str) {
      if (ch === "(") depth += 1;
      else if (ch === ")") depth -= 1;
      else if (ch === "," && depth === 0) {
        out.push(current.trim());
        current = "";
        continue;
      }
      current += ch;
    }
    if (current.trim()) out.push(current.trim());
    return out;
  }

  const ruleHeader = /(^|[}\n;])\s*([^{};@]+?)\s*\{/g;
  const leaked: string[] = [];
  for (const match of stripped.matchAll(ruleHeader)) {
    const header = match[2].trim();
    if (!header || header === "from" || header === "to" || /^\d+%/.test(header))
      continue;
    for (const selector of splitTopLevelCommas(header)) {
      if (
        /^(button|input|select|textarea|label|form|table|thead|tbody|tr|th|td|dialog|body|h[1-6]|p|pre|ul|ol|dl|dd|code|summary|\*|\[|:focus-visible)(\b|[:.[\s]|$)/.test(
          selector,
        ) &&
        !selector.startsWith("body:has(")
      ) {
        leaked.push(selector);
      }
    }
  }
  expect(leaked).toEqual([]);
});

test("console.css uses full-width desktop layout containers aligned with delino-ui AppShell", () => {
  const css = readFileSync(new URL("./console.css", import.meta.url), "utf8");
  expect(css).toMatch(/\.app-body\s*\{[^}]*max-width:\s*none;/);
  expect(css).toMatch(/#main\.app-main\s*\{[^}]*max-width:\s*none;/);
});

test("embedded mode renders Gateway Cloud sidebar context header on desktop and inside compact drawer", async () => {
  const media = mockMatchMedia(false);
  setHost(
    makeHost({
      organizationId: "org-1",
      organizationName: "Studio",
      organizationPath: "/orgs/studio",
    }),
  );

  render(
    <Workspace
      session={{ ID: "hosted" }}
      onReset={rs.fn()}
      onSignOut={rs.fn()}
    />,
  );
  await screen.findByText("https://api.example/v1");

  const sidebar = document.querySelector("aside.app-sidebar") as HTMLElement;
  expect(sidebar).not.toBeNull();
  expect(within(sidebar).getByText("Gateway Cloud")).toBeTruthy();
  expect(within(sidebar).getByText("Studio · /orgs/studio")).toBeTruthy();

  act(() => media.setMatches(true));
  act(() => {
    window.dispatchEvent(new CustomEvent("delino:mobile-nav-toggle"));
  });
  const drawer = screen.getByRole("dialog", { name: "Workspace" });
  expect(within(drawer).getByText("Gateway Cloud")).toBeTruthy();
  expect(within(drawer).getByText("Studio · /orgs/studio")).toBeTruthy();
});
