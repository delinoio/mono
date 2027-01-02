// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from "node:fs";
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { PermissionMode } from "@delino/sandcrew-protos/v1/common_pb";
import {
  ListSessionEventsResponseSchema,
  TranscriptEventSchema,
} from "@delino/sandcrew-protos/v1/session_pb";
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { QueryClient } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { AppShellNavProvider } from "delino-ui/app-shell";
import { type ComponentType, Fragment, type ReactNode } from "react";
import { Console } from "./App.tsx";
import { type Auth, AuthContextProvider } from "./auth.tsx";
import { AuthMode } from "./config.ts";
import { createMockTransport, MOCK_IDS, MOCK_USER } from "./mock/mock-api.ts";
import { TranscriptView } from "./pages/session-chat.tsx";
import { QueryClientTracker } from "./testing/query-client-teardown.ts";
import { buildTranscript } from "./transcript.ts";
import { COARSE_OR_COMPACT_QUERY, COMPACT_VIEWPORT_QUERY } from "./viewport.ts";

const css = readFileSync(new URL("./index.css", import.meta.url), "utf8");

const auth: Auth = {
  isLoading: false,
  isAuthenticated: true,
  userId: MOCK_USER,
  signIn: async () => {},
  signInFailed: false,
  signOutFailed: false,
  signOut: async () => {},
  getAccessToken: async () => "token",
};

const queryClients = new QueryClientTracker();
const originalMatchMedia = window.matchMedia;
const originalVisualViewport = Object.getOwnPropertyDescriptor(
  window,
  "visualViewport",
);

function stubMatchMedia(matcher: (query: string) => boolean) {
  window.matchMedia = ((query: string) =>
    ({
      matches: matcher(query),
      media: query,
      onchange: null,
      addEventListener: () => {},
      removeEventListener: () => {},
      addListener: () => {},
      removeListener: () => {},
      dispatchEvent: () => false,
    }) as MediaQueryList) as typeof window.matchMedia;
}

function renderConsoleAt(
  path: string,
  // The Console that hosts SandCrew provides the mobile navigation drawer.
  Host: ComponentType<{ children: ReactNode }> = Fragment,
  transport: Transport = createMockTransport({ agentStepMs: 5 }),
) {
  window.history.replaceState(null, "", path);
  return render(
    <Host>
      <AuthContextProvider value={auth}>
        <Console
          config={{
            apiOrigin: "https://api.test",
            authMode: AuthMode.Mock,
            logto: undefined,
          }}
          transport={transport}
          queryClient={queryClients.track(
            new QueryClient({
              defaultOptions: {
                queries: { retry: false },
                mutations: { retry: false },
              },
            }),
          )}
        />
      </AuthContextProvider>
    </Host>,
  );
}

beforeEach(() => {
  window.localStorage.clear();
  window.sessionStorage.clear();
});

afterEach(async () => {
  cleanup();
  await queryClients.dispose();
  window.matchMedia = originalMatchMedia;
  if (originalVisualViewport) {
    Object.defineProperty(window, "visualViewport", originalVisualViewport);
  } else {
    Reflect.deleteProperty(window, "visualViewport");
  }
});

describe("mobile CSS cascade and responsive layout", () => {
  test("isolates link styles from delino-ui buttons and clears nested shell min-height", () => {
    expect(css).toContain("a:where(:not(.dui-button)) {");
    expect(css).toContain("a:where(:not(.dui-button)):hover {");
    expect(css).toContain("a:where(:not(.dui-button)):focus-visible {");
    expect(css).not.toMatch(/(?:^|\n)a\s*\{/);
    expect(css).toMatch(
      /\.console-product-shell\s+\.dui-app-shell\s*\{\s*min-height:\s*0;\s*\}/,
    );
  });

  test("wraps a long end reason inside a list row", () => {
    expect(css).toMatch(
      /\.list-row > \.dui-badge \{[\s\S]*?max-inline-size:\s*100%;[\s\S]*?padding-block:\s*4px;[\s\S]*?line-height:\s*1\.25;[\s\S]*?white-space:\s*normal;[\s\S]*?overflow-wrap:\s*anywhere;/,
    );
  });

  test("wraps a long end reason inside the session metadata header", () => {
    expect(css).toMatch(
      /\.page-header \.dui-page-actions > \.dui-badge \{[\s\S]*?max-inline-size:\s*100%;[\s\S]*?padding-block:\s*4px;[\s\S]*?line-height:\s*1\.25;[\s\S]*?white-space:\s*normal;[\s\S]*?overflow-wrap:\s*anywhere;/,
    );
  });

  test("wraps list rows up to 900px and guards detail/field grids", () => {
    expect(css).toMatch(
      /@media \(max-width: 900px\) \{[\s\S]*?\.list-row \{[\s\S]*?flex-wrap:\s*wrap;/,
    );
    expect(css).toContain(
      "grid-template-columns: repeat(auto-fill, minmax(min(220px, 100%), 1fr));",
    );
    expect(css).toContain(
      "grid-template-columns: repeat(auto-fit, minmax(min(220px, 100%), 1fr));",
    );
    expect(css).toMatch(
      /\.tabs-toolbar \{[\s\S]*?overscroll-behavior-x:\s*contain;[\s\S]*?-webkit-overflow-scrolling:\s*touch;/,
    );
  });

  test("styles mobile composer safe area, code block height cap, and touch permission buttons", () => {
    expect(css).toContain(
      "padding-bottom: calc(12px + env(safe-area-inset-bottom, 0px));",
    );
    expect(css).toMatch(
      /@media \(max-width: 600px\) \{[\s\S]*?\.composer \.dui-textarea \{[\s\S]*?max-height:\s*30dvh;/,
    );
    expect(css).toMatch(
      /@media \(max-width: 760px\) \{[\s\S]*?\.code-block,\s*\.diff-lines \{[\s\S]*?max-height:\s*260px;[\s\S]*?overflow:\s*auto;/,
    );
    expect(css).toMatch(
      /@media \(max-width: 760px\), \(pointer: coarse\) \{[\s\S]*?\.chat-permission-options \.dui-button \{[\s\S]*?min-height:\s*44px;[\s\S]*?min-width:\s*0;[\s\S]*?max-width:\s*100%;[\s\S]*?overflow-wrap:\s*anywhere;[\s\S]*?white-space:\s*normal;/,
    );
  });

  test("wraps unbroken text in chat dividers", () => {
    expect(css).toMatch(
      /\.chat-divider \{[^}]*min-width:\s*0;[^}]*max-width:\s*100%;[^}]*overflow-wrap:\s*anywhere;/,
    );
  });

  test("wraps unbroken permission answers in their card", () => {
    expect(css).toMatch(
      /\.chat-permission p \{[^}]*overflow-wrap:\s*anywhere;/,
    );
  });

  test("wraps unbroken tool output and terminal identifiers in expanded details", () => {
    expect(css).toMatch(/\.chat-tool \{[^}]*overflow-wrap:\s*anywhere;/);
  });

  test("wraps a long selected credential file name inside the compact dialog", () => {
    expect(css).toMatch(/\.file-field \{[^}]*min-width:\s*0;/);
    expect(css).toMatch(
      /\.file-field \.muted \{[^}]*overflow-wrap:\s*anywhere;/,
    );
  });

  test("shows the read-only policy row in the compact header without clipping", () => {
    expect(css).toMatch(
      /\.chat-page > \.page-header\.chat-context-bar\.chat-context-bar-readonly \{\s*flex-wrap:\s*wrap;\s*\}/,
    );
    expect(css).toMatch(
      /\.chat-context-policy \{[\s\S]*?flex:\s*1 0 100%;[\s\S]*?color:\s*var\(--dui-color-text-muted\);/,
    );
    expect(css).toMatch(
      /\.chat-policy \{[\s\S]*?color:\s*var\(--dui-color-text\);/,
    );
  });

  test("bounds and truncates the compact chat header status badge without clipping the menu button", () => {
    expect(css).toMatch(
      /\.chat-context-title \{[\s\S]*?flex:\s*1 1 0;[\s\S]*?min-width:\s*0;/,
    );
    expect(css).toMatch(
      /\.chat-context-actions \{[\s\S]*?flex:\s*0 1 auto;[\s\S]*?min-width:\s*0;[\s\S]*?max-width:\s*55%;/,
    );
    expect(css).toMatch(
      /\.chat-context-actions \.dui-badge \{[\s\S]*?display:\s*block;[\s\S]*?min-width:\s*0;[\s\S]*?overflow:\s*hidden;[\s\S]*?text-overflow:\s*ellipsis;[\s\S]*?white-space:\s*nowrap;/,
    );
    expect(css).toMatch(
      /\.chat-context-menu-trigger \{[\s\S]*?flex-shrink:\s*0;/,
    );
  });
});

describe("mobile chat header", () => {
  test("collapses into a 1-line context bar with back link and actions menu at <= 760px", async () => {
    stubMatchMedia(
      (query) =>
        query === COMPACT_VIEWPORT_QUERY || query === COARSE_OR_COMPACT_QUERY,
    );
    renderConsoleAt(
      `/orgs/${MOCK_IDS.acme}/sessions/${MOCK_IDS.activeSession}`,
    );

    const back = await screen.findByRole("link", {
      name: "Back to the sessions",
    });
    expect(back.getAttribute("href")).toBe(`/orgs/${MOCK_IDS.acme}/sessions`);
    expect(screen.queryByRole("button", { name: "Mode and model" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Delete session" })).toBeNull();

    const trigger = screen.getByRole("button", { name: "Session actions" });
    await act(async () => {
      fireEvent.click(trigger);
    });

    const optionsItem = await screen.findByRole("menuitem", {
      name: "Mode and model",
    });
    const deleteItem = screen.getByRole("menuitem", { name: "Delete session" });
    expect(optionsItem).toBeTruthy();
    expect(deleteItem.hasAttribute("data-destructive")).toBe(true);

    await act(async () => {
      fireEvent.click(optionsItem);
    });
    const optionsDialog = await screen.findByRole("dialog", {
      name: "Mode and model",
    });
    await act(async () => {
      fireEvent.click(
        within(optionsDialog).getByRole("button", { name: "Done" }),
      );
    });

    await act(async () => {
      fireEvent.click(trigger);
    });
    const deleteAgain = await screen.findByRole("menuitem", {
      name: "Delete session",
    });
    await act(async () => {
      fireEvent.click(deleteAgain);
    });
    expect(
      await screen.findByRole("alertdialog", { name: /Delete/ }),
    ).toBeTruthy();
  });

  test("shows the read-only policy after the initial mode snapshot in the compact header and transcript", async () => {
    stubMatchMedia(
      (query) =>
        query === COMPACT_VIEWPORT_QUERY || query === COARSE_OR_COMPACT_QUERY,
    );
    const base = createMockTransport({ agentStepMs: 5 });
    const transport: Transport = {
      ...base,
      async unary(method, ...rest) {
        const response = await base.unary(method, ...rest);
        if (method.name !== "ListSessionEvents") return response;
        return {
          ...response,
          message: create(ListSessionEventsResponseSchema, {
            events: [
              create(TranscriptEventSchema, {
                sequence: 100_000n,
                event: {
                  case: "modeChanged",
                  value: {
                    currentModeId: "plan",
                    availableModes: [{ modeId: "plan", name: "Plan" }],
                    permissionMode: PermissionMode.READ_ONLY,
                  },
                },
              }),
            ],
            nextSequence: 0n,
          }),
        } as never;
      },
    };
    renderConsoleAt(
      `/orgs/${MOCK_IDS.acme}/sessions/${MOCK_IDS.activeSession}`,
      Fragment,
      transport,
    );
    const description = await screen.findByText("Claude Code · Read-only");
    expect(description.classList.contains("chat-context-policy")).toBe(true);
    expect(description.parentElement?.tagName).toBe("HEADER");
    expect(
      description
        .closest("header")
        ?.classList.contains("chat-context-bar-readonly"),
    ).toBe(true);
    const policy = screen.getByText("Mode: Plan · Read-only");
    expect(policy.classList.contains("chat-policy")).toBe(true);
    expect(policy.closest("section[aria-label='Transcript']")).not.toBeNull();
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Session actions" }));
    });
    expect(
      screen.queryByRole("menuitem", { name: "Mode and model" }),
    ).toBeNull();
  });

  test("keeps direct desktop action buttons above 760px", async () => {
    stubMatchMedia(() => false);
    renderConsoleAt(
      `/orgs/${MOCK_IDS.acme}/sessions/${MOCK_IDS.activeSession}`,
    );

    expect(
      await screen.findByRole("button", { name: "Mode and model" }),
    ).toBeTruthy();
    expect(screen.getByRole("button", { name: "Delete session" })).toBeTruthy();
    expect(
      screen.queryByRole("button", { name: "Session actions" }),
    ).toBeNull();
  });
});

describe("mobile navigation drawer focus", () => {
  test("leaves no focus on the link that left the page when Back arrives in the open drawer", async () => {
    stubMatchMedia((query) => query === "(max-width: 900px)");
    window.history.replaceState(
      null,
      "",
      `/orgs/${MOCK_IDS.acme}/settings/organization`,
    );
    window.history.pushState(null, "", `/orgs/${MOCK_IDS.acme}/settings`);
    renderConsoleAt(window.location.pathname, AppShellNavProvider);
    await screen.findByRole("heading", { level: 1, name: "Settings" });
    await act(async () => {
      fireEvent.click(
        screen.getByRole("button", { name: "Open navigation menu" }),
      );
    });
    const drawer = await screen.findByRole("dialog", { name: "Organization" });
    const left = within(drawer).getByRole("link", { name: "Settings" });
    act(() => left.focus());

    await act(async () => {
      window.history.back();
      await new Promise((resolve) => setTimeout(resolve, 20));
    });

    expect(window.location.pathname).toBe(
      `/orgs/${MOCK_IDS.acme}/settings/organization`,
    );
    // The shared shell can close the drawer on Back, so the test does not
    // require a particular new target.
    expect(document.activeElement).not.toBe(left);
  });
});

describe("mobile navigation drawer navigation focus", () => {
  test("focuses the page heading after a drawer link opens another page", async () => {
    stubMatchMedia((query) => query === "(max-width: 900px)");
    window.history.replaceState(null, "", `/orgs/${MOCK_IDS.acme}/settings`);
    renderConsoleAt(window.location.pathname, AppShellNavProvider);
    await screen.findByRole("heading", { level: 1, name: "Settings" });
    await act(async () => {
      fireEvent.click(
        screen.getByRole("button", { name: "Open navigation menu" }),
      );
    });
    const drawer = await screen.findByRole("dialog", { name: "Organization" });
    const link = within(drawer).getByRole("link", {
      name: "Organization settings",
    });
    act(() => link.focus());

    await act(async () => {
      fireEvent.click(link);
      await new Promise((resolve) => setTimeout(resolve, 60));
    });

    expect(window.location.pathname).toBe(
      `/orgs/${MOCK_IDS.acme}/settings/organization`,
    );
    const heading = await screen.findByRole("heading", {
      level: 1,
      name: "Organization settings",
    });
    await waitFor(() => expect(document.activeElement).toBe(heading));
  });
});

describe("mobile navigation drawer notification navigation", () => {
  let container: EventTarget;
  let original: PropertyDescriptor | undefined;

  beforeEach(() => {
    original = Object.getOwnPropertyDescriptor(navigator, "serviceWorker");
    container = new EventTarget();
    Object.defineProperty(navigator, "serviceWorker", {
      configurable: true,
      value: container,
    });
  });

  afterEach(() => {
    if (original) {
      Object.defineProperty(navigator, "serviceWorker", original);
    } else {
      Reflect.deleteProperty(navigator, "serviceWorker");
    }
  });

  test("closes the drawer when a committed notification opens a chat", async () => {
    stubMatchMedia(
      (query) =>
        query === "(max-width: 900px)" ||
        query === COMPACT_VIEWPORT_QUERY ||
        query === COARSE_OR_COMPACT_QUERY,
    );
    renderConsoleAt(
      `/orgs/${MOCK_IDS.acme}/settings?tab=notifications`,
      AppShellNavProvider,
      createMockTransport({
        agentStepMs: 5,
        pausedEmptySession: () => true,
      }),
    );
    await screen.findByRole("heading", { name: "Settings" });
    await screen.findByRole("heading", { name: "Notifications" });
    await act(async () => {
      fireEvent.click(
        screen.getByRole("button", { name: "Open navigation menu" }),
      );
    });
    const drawer = await screen.findByRole("dialog", { name: "Organization" });
    const focusedLink = within(drawer).getByRole("link", {
      name: "Settings",
    });
    act(() => focusedLink.focus());

    const chatPath = `/orgs/${MOCK_IDS.acme}/sessions/${MOCK_IDS.pausedEmptySession}`;
    const channel = new MessageChannel();
    const answers: unknown[] = [];
    channel.port1.onmessage = (event) => answers.push(event.data);
    act(() => {
      container.dispatchEvent(
        new MessageEvent("message", {
          data: { type: "open-chat", url: chatPath },
          ports: [channel.port2],
        }),
      );
    });
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 20));
    });
    channel.port1.postMessage({ commit: true, protocol: 2 });
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 20));
    });
    channel.port1.postMessage({ go: true });
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 1100));
    });

    expect(answers).toEqual([
      { ready: true, protocol: 2 },
      { claimed: true },
      { committed: true },
    ]);
    expect(window.location.pathname).toBe(chatPath);
    expect(screen.queryByRole("dialog", { name: "Organization" })).toBeNull();
    const heading = await screen.findByRole("heading", {
      level: 1,
      name: "Resume the build tools",
    });
    expect(heading.closest("main")).not.toBeNull();
    expect(heading.closest("[inert], [aria-hidden='true']")).toBeNull();
    expect(document.querySelector("main")?.closest("[inert]")).toBeNull();
    expect(document.activeElement?.closest("[role='dialog']")).toBeNull();
    expect(
      document.activeElement?.closest("[inert], [aria-hidden='true']"),
    ).toBeNull();

    await act(async () => {
      fireEvent.keyDown(document, { key: "Escape" });
    });
    expect(screen.queryByRole("dialog", { name: "Organization" })).toBeNull();
    expect(window.location.pathname).toBe(chatPath);
  });
});

describe("mobile autoFocus suppression", () => {
  test("does not auto-focus the chat composer on mobile or coarse pointers", async () => {
    stubMatchMedia((query) => query === COARSE_OR_COMPACT_QUERY);
    renderConsoleAt(
      `/orgs/${MOCK_IDS.acme}/sessions/${MOCK_IDS.activeSession}`,
    );

    const composer = await screen.findByRole("textbox", { name: "Message" });
    expect(document.activeElement).not.toBe(composer);
  });

  test("does not auto-focus the ended session restart input on mobile or coarse pointers", async () => {
    stubMatchMedia((query) => query === COARSE_OR_COMPACT_QUERY);
    renderConsoleAt(`/orgs/${MOCK_IDS.acme}/sessions/${MOCK_IDS.endedSession}`);

    const firstMessage = await screen.findByRole("textbox", {
      name: "First message of the new session",
    });
    expect(document.activeElement).not.toBe(firstMessage);
  });

  test("does not auto-focus the new-session first message on mobile or coarse pointers", async () => {
    stubMatchMedia((query) => query === COARSE_OR_COMPACT_QUERY);
    renderConsoleAt(`/orgs/${MOCK_IDS.acme}/sessions/new`);

    const firstMessage = await screen.findByRole("textbox", {
      name: "First message",
    });
    expect(document.activeElement).not.toBe(firstMessage);
  });

  test("focuses the new-session first message on fine-pointer desktops", async () => {
    stubMatchMedia(() => false);
    renderConsoleAt(`/orgs/${MOCK_IDS.acme}/sessions/new`);

    const firstMessage = await screen.findByRole("textbox", {
      name: "First message",
    });
    expect(document.activeElement).toBe(firstMessage);
  });

  test("does not auto-focus the credential dialog value on mobile or coarse pointers", async () => {
    stubMatchMedia((query) => query === COARSE_OR_COMPACT_QUERY);
    renderConsoleAt(`/orgs/${MOCK_IDS.acme}/settings`);

    fireEvent.click(
      await screen.findByRole("button", {
        name: "Set the Claude Code credential",
      }),
    );
    const dialog = await screen.findByRole("dialog");
    const value = within(dialog).getByLabelText("API key");
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 50));
    });
    expect(document.activeElement).not.toBe(value);
  });

  test("focuses the credential dialog value on fine-pointer desktops", async () => {
    stubMatchMedia(() => false);
    renderConsoleAt(`/orgs/${MOCK_IDS.acme}/settings`);

    fireEvent.click(
      await screen.findByRole("button", {
        name: "Set the Claude Code credential",
      }),
    );
    const dialog = await screen.findByRole("dialog");
    const value = within(dialog).getByLabelText("API key");
    await waitFor(() => expect(document.activeElement).toBe(value));
  });

  test("does not auto-focus the secret name on mobile or coarse pointers", async () => {
    stubMatchMedia((query) => query === COARSE_OR_COMPACT_QUERY);
    renderConsoleAt(`/orgs/${MOCK_IDS.acme}/settings`);

    const add = await screen.findByRole("button", { name: "Add secret" });
    await waitFor(() =>
      expect((add as HTMLButtonElement).disabled).toBe(false),
    );
    fireEvent.click(add);
    const dialog = await screen.findByRole("dialog");
    const name = within(dialog).getByRole("textbox", { name: "Name" });
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 50));
    });
    expect(document.activeElement).not.toBe(name);
  });

  test("focuses the secret name on fine-pointer desktops", async () => {
    stubMatchMedia(() => false);
    renderConsoleAt(`/orgs/${MOCK_IDS.acme}/settings`);

    const add = await screen.findByRole("button", { name: "Add secret" });
    await waitFor(() =>
      expect((add as HTMLButtonElement).disabled).toBe(false),
    );
    fireEvent.click(add);
    const dialog = await screen.findByRole("dialog");
    const name = within(dialog).getByRole("textbox", { name: "Name" });
    await waitFor(() => expect(document.activeElement).toBe(name));
  });
});

describe("TranscriptView visualViewport handling", () => {
  const chunks = (...values: string[]) =>
    buildTranscript(
      values.map((value, index) =>
        create(TranscriptEventSchema, {
          sequence: BigInt(index + 1),
          event: {
            case: "agentMessageChunk",
            value: { content: { block: { case: "text", value } } },
          },
        }),
      ),
    );

  test("follows on visualViewport resize and checks scroll position against visualViewport.offsetTop + height", () => {
    const listeners = new Map<string, Set<EventListener>>();
    const viewport = {
      offsetTop: 0,
      height: 360,
      addEventListener(type: string, listener: EventListener) {
        let set = listeners.get(type);
        if (!set) {
          set = new Set();
          listeners.set(type, set);
        }
        set.add(listener);
      },
      removeEventListener(type: string, listener: EventListener) {
        listeners.get(type)?.delete(listener);
      },
      dispatch(type: string) {
        for (const listener of listeners.get(type) ?? []) {
          listener(new Event(type));
        }
      },
    };
    Object.defineProperty(window, "visualViewport", {
      configurable: true,
      value: viewport,
    });

    const scrolls: unknown[] = [];
    const originalScrollIntoView = Element.prototype.scrollIntoView;
    Element.prototype.scrollIntoView = function (arg) {
      scrolls.push(arg);
    };
    try {
      const view = (values: string[]) => (
        <TranscriptView
          transcript={chunks(...values)}
          loaded
          loadError={undefined}
          onRetry={() => {}}
        />
      );
      const { rerender, container, unmount } = render(view(["Hi"]));
      expect(scrolls).toHaveLength(1);

      // Soft keyboard opens and shrinks visualViewport: transcript stays pinned.
      act(() => {
        viewport.dispatch("resize");
      });
      expect(scrolls).toHaveLength(2);

      // Marker is below visualViewport bottom (0 + 360) even if inside window.innerHeight.
      const marker = container.querySelector(".chat")!.lastElementChild!;
      marker.getBoundingClientRect = () => ({ top: 500 }) as DOMRect;
      fireEvent.scroll(window);

      rerender(view(["Hi", " more"]));
      expect(scrolls).toHaveLength(2);

      unmount();
      expect(listeners.get("resize")?.size ?? 0).toBe(0);
      expect(listeners.get("scroll")?.size ?? 0).toBe(0);
    } finally {
      Element.prototype.scrollIntoView = originalScrollIntoView;
    }
  });

  test("keeps following when pinch-zoomed with a nonzero visualViewport.offsetTop", () => {
    const listeners = new Map<string, Set<EventListener>>();
    const viewport = {
      offsetTop: 300,
      height: 400,
      addEventListener(type: string, listener: EventListener) {
        let set = listeners.get(type);
        if (!set) {
          set = new Set();
          listeners.set(type, set);
        }
        set.add(listener);
      },
      removeEventListener(type: string, listener: EventListener) {
        listeners.get(type)?.delete(listener);
      },
      dispatch(type: string) {
        for (const listener of listeners.get(type) ?? []) {
          listener(new Event(type));
        }
      },
    };
    Object.defineProperty(window, "visualViewport", {
      configurable: true,
      value: viewport,
    });

    const composer = document.createElement("form");
    composer.getBoundingClientRect = () => ({ height: 100 }) as DOMRect;
    const composerRef = { current: composer };

    const scrolls: unknown[] = [];
    const originalScrollIntoView = Element.prototype.scrollIntoView;
    Element.prototype.scrollIntoView = function (arg) {
      scrolls.push(arg);
    };
    try {
      const view = (values: string[]) => (
        <TranscriptView
          transcript={chunks(...values)}
          loaded
          loadError={undefined}
          onRetry={() => {}}
          composerRef={composerRef}
        />
      );
      const { rerender, container, unmount } = render(view(["Hi"]));
      expect(scrolls).toHaveLength(1);

      // Visual viewport spans layout-viewport y=[300, 700]; with a 100px composer
      // the unobstructed bottom edge is at y=600, so top=600 must stay following.
      const marker = container.querySelector(".chat")!.lastElementChild!;
      marker.getBoundingClientRect = () => ({ top: 600 }) as DOMRect;
      act(() => {
        viewport.dispatch("scroll");
      });

      rerender(view(["Hi", " more"]));
      expect(scrolls).toHaveLength(2);

      // Once scrolled above the end (marker past 600 + 24px slack), stop following.
      marker.getBoundingClientRect = () => ({ top: 650 }) as DOMRect;
      act(() => {
        viewport.dispatch("scroll");
      });

      rerender(view(["Hi", " more", " chunks"]));
      expect(scrolls).toHaveLength(2);

      unmount();
      expect(listeners.get("resize")?.size ?? 0).toBe(0);
      expect(listeners.get("scroll")?.size ?? 0).toBe(0);
    } finally {
      Element.prototype.scrollIntoView = originalScrollIntoView;
    }
  });

  test("caps fixed-width OrgShell loading placeholders to their container width", () => {
    const pendingTransport: Transport = {
      ...createMockTransport({ agentStepMs: 5 }),
      unary: (_method, signal) =>
        new Promise((_resolve, reject) => {
          signal?.addEventListener(
            "abort",
            () => reject(new ConnectError("aborted", Code.Canceled)),
            { once: true },
          );
        }),
    };
    const { container } = renderConsoleAt(
      `/orgs/${MOCK_IDS.acme}/sessions`,
      Fragment,
      pendingTransport,
    );
    const main = container.querySelector(".dui-shell-skeleton-main");
    expect(main).not.toBeNull();
    const fixedWidthPlaceholders = [...(main?.children ?? [])].filter(
      (el): el is HTMLElement =>
        el.classList.contains("dui-skeleton") &&
        (el as HTMLElement).style.width !== "",
    );
    expect(fixedWidthPlaceholders.map((el) => el.style.width)).toEqual([
      "220px",
      "320px",
    ]);
    expect(fixedWidthPlaceholders.map((el) => el.style.maxWidth)).toEqual([
      "100%",
      "100%",
    ]);
  });
});
