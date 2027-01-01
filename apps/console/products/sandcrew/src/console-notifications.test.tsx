// SPDX-License-Identifier: Apache-2.0
import { useLayoutEffect } from "react";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  rs,
  test,
} from "@rstest/core";
import { act, cleanup, render, screen } from "@testing-library/react";
import { RouterProvider, useRouter } from "./router.tsx";
import { usePageVisible } from "./streams.ts";
import {
  afterEach as afterEachConsoleTest,
  beforeEach as beforeEachConsoleTest,
  ACME,
  settle,
} from "./console-test-support.tsx";

beforeEach(beforeEachConsoleTest);
afterEach(afterEachConsoleTest);

describe("page visibility subscription", () => {
  let state = "visible";
  const original = Object.getOwnPropertyDescriptor(document, "visibilityState");

  function setVisibility(next: string) {
    state = next;
    document.dispatchEvent(new Event("visibilitychange"));
  }

  beforeEach(() => {
    state = "visible";
    Object.defineProperty(document, "visibilityState", {
      configurable: true,
      get: () => state,
    });
    return () => {
      cleanup();
      if (original) {
        Object.defineProperty(document, "visibilityState", original);
      } else {
        delete (document as { visibilityState?: string }).visibilityState;
      }
    };
  });

  /** Changes visibility in a layout effect, which runs before subscribing. */
  function Probe({ during }: { during?: string }) {
    const visible = usePageVisible();
    useLayoutEffect(() => {
      if (during) {
        setVisibility(during);
      }
    }, [during]);
    return <p data-testid="visible">{String(visible)}</p>;
  }

  test("settles hidden when the page hides before the subscription", async () => {
    render(<Probe during="hidden" />);
    await settle();
    expect(screen.getByTestId("visible").textContent).toBe("false");
  });

  test("settles visible when the page shows before the subscription", async () => {
    state = "hidden";
    render(<Probe during="visible" />);
    await settle();
    expect(screen.getByTestId("visible").textContent).toBe("true");
  });

  test("follows later changes and unsubscribes on unmount", async () => {
    const { unmount } = render(<Probe />);
    expect(screen.getByTestId("visible").textContent).toBe("true");
    await act(async () => setVisibility("hidden"));
    expect(screen.getByTestId("visible").textContent).toBe("false");
    await act(async () => setVisibility("visible"));
    expect(screen.getByTestId("visible").textContent).toBe("true");

    const removed = rs.spyOn(document, "removeEventListener");
    unmount();
    expect(removed).toHaveBeenCalledWith(
      "visibilitychange",
      expect.any(Function),
    );
    removed.mockRestore();
  });
});

describe("notification click routing in the router", () => {
  const SETTINGS = `/orgs/${ACME}/settings`;
  const CHAT = `/orgs/${ACME}/sessions/s1`;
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

  function Probe() {
    const { route } = useRouter();
    return <p data-testid="route">{route.id}</p>;
  }

  /** Delivers an open-chat message and returns the worker's end of the port. */
  function deliver(url: string) {
    const channel = new MessageChannel();
    const events: unknown[] = [];
    channel.port1.onmessage = (event) => events.push(event.data);
    const event = new MessageEvent("message", {
      data: { type: "open-chat", url },
      ports: [channel.port2],
    });
    act(() => {
      container.dispatchEvent(event);
    });
    return { port: channel.port1, events };
  }

  const tick = () =>
    act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 20));
    });

  test("answers ready without navigating and navigates only on commit", async () => {
    window.history.replaceState(null, "", SETTINGS);
    render(
      <RouterProvider>
        <Probe />
      </RouterProvider>,
    );
    const before = window.history.length;
    const { port, events } = deliver(CHAT);
    await tick();
    expect(events).toEqual([{ ready: true, protocol: 2 }]);
    expect(window.location.pathname).toBe(SETTINGS);
    expect(window.history.length).toBe(before);
    port.postMessage({ commit: true, protocol: 2 });
    await tick();
    // A claim does not navigate: only `go` does.
    expect(events).toEqual([{ ready: true, protocol: 2 }, { claimed: true }]);
    expect(window.location.pathname).toBe(SETTINGS);
    expect(window.history.length).toBe(before);
    port.postMessage({ go: true });
    await tick();
    expect(window.location.pathname).toBe(CHAT);
    expect(window.history.length).toBe(before + 1);
    // The tab confirms the navigation so the worker releases the channel.
    expect(events).toEqual([
      { ready: true, protocol: 2 },
      { claimed: true },
      { committed: true },
    ]);
  });

  test("a tab that claimed but never receives go keeps its route and history", async () => {
    window.history.replaceState(null, "", SETTINGS);
    render(
      <RouterProvider>
        <Probe />
      </RouterProvider>,
    );
    const before = window.history.length;
    const { port, events } = deliver(CHAT);
    await tick();
    port.postMessage({ commit: true, protocol: 2 });
    await tick();
    // The worker gave up on this claim and closed the channel.
    port.close();
    await tick();
    expect(events).toEqual([{ ready: true, protocol: 2 }, { claimed: true }]);
    expect(window.location.pathname).toBe(SETTINGS);
    expect(window.history.length).toBe(before);
  });

  test("a tab on the sign-in callback declines and keeps its route and history", async () => {
    window.history.replaceState(null, "", "/callback?code=abc&state=xyz");
    render(
      <RouterProvider>
        <Probe />
      </RouterProvider>,
    );
    const before = window.history.length;
    const { port, events } = deliver(CHAT);
    await tick();
    expect(events).toEqual([{ ready: false }]);
    // A late commit or go must not navigate the callback tab either.
    port.postMessage({ commit: true, protocol: 2 });
    port.postMessage({ go: true });
    await tick();
    expect(window.location.pathname).toBe("/callback");
    expect(window.location.search).toBe("?code=abc&state=xyz");
    expect(window.history.length).toBe(before);
    expect(screen.getByTestId("route").textContent).toBe("SIGN_IN_CALLBACK");
  });

  test("a stale tab whose port the worker closed keeps its route and history", async () => {
    window.history.replaceState(null, "", SETTINGS);
    render(
      <RouterProvider>
        <Probe />
      </RouterProvider>,
    );
    const before = window.history.length;
    const { port } = deliver(CHAT);
    // The worker timed out or chose another destination and closed its port.
    port.close();
    await tick();
    expect(window.location.pathname).toBe(SETTINGS);
    expect(window.history.length).toBe(before);
    expect(screen.getByTestId("route").textContent).toBe("SETTINGS_USER");
  });

  test("a committed tab that already shows the chat adds no history entry", async () => {
    window.history.replaceState(null, "", CHAT);
    render(
      <RouterProvider>
        <Probe />
      </RouterProvider>,
    );
    const before = window.history.length;
    const { port, events } = deliver(CHAT);
    await tick();
    port.postMessage({ commit: true, protocol: 2 });
    await tick();
    port.postMessage({ go: true });
    await tick();
    expect(window.location.pathname).toBe(CHAT);
    expect(window.history.length).toBe(before);
    expect(events).toEqual([
      { ready: true, protocol: 2 },
      { claimed: true },
      { committed: true },
    ]);
  });

  test.each([
    { name: "a trailing slash", suffix: "/" },
    { name: "a query parameter", suffix: "?from=notification" },
    { name: "a fragment", suffix: "#latest" },
  ])(
    "a committed tab that shows the chat with $name adds no history entry",
    async ({ suffix }) => {
      window.history.replaceState(null, "", SETTINGS);
      window.history.pushState(null, "", `${CHAT}${suffix}`);
      render(
        <RouterProvider>
          <Probe />
        </RouterProvider>,
      );
      const before = window.history.length;
      const { port, events } = deliver(CHAT);
      await tick();
      port.postMessage({ commit: true, protocol: 2 });
      await tick();
      port.postMessage({ go: true });
      await tick();
      expect(
        window.location.pathname +
          window.location.search +
          window.location.hash,
      ).toBe(`${CHAT}${suffix}`);
      expect(window.history.length).toBe(before);
      expect(events).toEqual([
        { ready: true, protocol: 2 },
        { claimed: true },
        { committed: true },
      ]);
      await act(async () => {
        window.history.back();
        await new Promise((resolve) => setTimeout(resolve, 20));
      });
      expect(window.location.pathname).toBe(SETTINGS);
    },
  );

  test("a commit without a protocol cannot navigate the tab", async () => {
    window.history.replaceState(null, "", SETTINGS);
    render(
      <RouterProvider>
        <Probe />
      </RouterProvider>,
    );
    const before = window.history.length;
    const { port, events } = deliver(CHAT);
    await tick();
    expect(window.location.pathname).toBe(SETTINGS);
    port.postMessage({ commit: true });
    port.postMessage({ go: true });
    await tick();
    expect(window.location.pathname).toBe(SETTINGS);
    expect(window.history.length).toBe(before);
    expect(events).toEqual([{ ready: true, protocol: 2 }]);
  });

  // The console embed mounts the router, so the tab shows `/orgs/{slug}/sandcrew/…`
  // while the worker still sends `/orgs/{org}/…`.
  describe("in a mounted console", () => {
    const mount = { organizationPath: "/orgs/acme", organizationId: ACME };
    const MOUNTED_CHAT = "/orgs/acme/sandcrew/sessions/s1";

    afterEach(() => {
      rs.restoreAllMocks();
    });

    function renderAt(path: string) {
      window.history.replaceState(null, "", path);
      render(
        <RouterProvider mount={mount}>
          <Probe />
        </RouterProvider>,
      );
      return {
        before: window.history.length,
        push: rs.spyOn(window.history, "pushState"),
      };
    }

    test.each([
      {
        name: "claim and go",
        messages: [{ commit: true, protocol: 2 }, { go: true }],
        answers: [{ claimed: true }, { committed: true }],
      },
      {
        name: "a commit without a protocol",
        messages: [{ commit: true }],
        answers: [],
      },
    ])(
      "a tab that already shows the chat adds no history entry after $name",
      async ({ messages, answers }) => {
        const { before, push } = renderAt(MOUNTED_CHAT);
        const { port, events } = deliver(CHAT);
        await tick();
        for (const message of messages) {
          port.postMessage(message);
          await tick();
        }
        expect(push).not.toHaveBeenCalled();
        expect(window.location.pathname).toBe(MOUNTED_CHAT);
        expect(window.history.length).toBe(before);
        expect(events).toEqual([{ ready: true, protocol: 2 }, ...answers]);
      },
    );

    test.each([
      { name: "a trailing slash", suffix: "/" },
      { name: "a query parameter", suffix: "?from=notification" },
      { name: "a fragment", suffix: "#latest" },
    ])(
      "a tab that shows the chat with $name adds no history entry",
      async ({ suffix }) => {
        window.history.replaceState(null, "", "/orgs/acme/sandcrew/settings");
        window.history.pushState(null, "", `${MOUNTED_CHAT}${suffix}`);
        render(
          <RouterProvider mount={mount}>
            <Probe />
          </RouterProvider>,
        );
        const before = window.history.length;
        const push = rs.spyOn(window.history, "pushState");
        const { port, events } = deliver(CHAT);
        await tick();
        port.postMessage({ commit: true, protocol: 2 });
        await tick();
        port.postMessage({ go: true });
        await tick();
        expect(push).not.toHaveBeenCalled();
        expect(
          window.location.pathname +
            window.location.search +
            window.location.hash,
        ).toBe(`${MOUNTED_CHAT}${suffix}`);
        expect(window.history.length).toBe(before);
        expect(events).toEqual([
          { ready: true, protocol: 2 },
          { claimed: true },
          { committed: true },
        ]);
        await act(async () => {
          window.history.back();
          await new Promise((resolve) => setTimeout(resolve, 20));
        });
        expect(window.location.pathname).toBe("/orgs/acme/sandcrew/settings");
      },
    );

    test("a tab that shows another chat adds one history entry after go", async () => {
      const { before, push } = renderAt(MOUNTED_CHAT);
      const { port, events } = deliver(`/orgs/${ACME}/sessions/s2`);
      await tick();
      port.postMessage({ commit: true, protocol: 2 });
      await tick();
      // A claim does not navigate: only `go` does.
      expect(push).not.toHaveBeenCalled();
      expect(window.location.pathname).toBe(MOUNTED_CHAT);
      port.postMessage({ go: true });
      await tick();
      expect(push).toHaveBeenCalledTimes(1);
      expect(window.location.pathname).toBe("/orgs/acme/sandcrew/sessions/s2");
      expect(window.history.length).toBe(before + 1);
      expect(events).toEqual([
        { ready: true, protocol: 2 },
        { claimed: true },
        { committed: true },
      ]);
    });

    test.each([
      {
        name: "a target outside the organization's sessions",
        path: MOUNTED_CHAT,
        target: `/orgs/${ACME}/`,
      },
      {
        name: "a click on the sign-in callback",
        path: "/callback?code=abc&state=xyz",
        target: CHAT,
      },
    ])("declines $name", async ({ path, target }) => {
      const { before, push } = renderAt(path);
      const { port, events } = deliver(target);
      await tick();
      port.postMessage({ commit: true, protocol: 2 });
      port.postMessage({ go: true });
      await tick();
      expect(events).toEqual([{ ready: false }]);
      expect(push).not.toHaveBeenCalled();
      expect(window.location.pathname + window.location.search).toBe(path);
      expect(window.history.length).toBe(before);
    });
  });
});
