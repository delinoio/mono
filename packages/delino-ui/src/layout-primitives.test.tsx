// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, rs, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { renderToStaticMarkup } from "react-dom/server";
import {
  AppShell,
  AppShellNavProvider,
  AppShellSkeleton,
  AppSidebar,
  AppSidebarContextHeader,
  AppSidebarGroup,
  AppSwitcher,
  AppTopBar,
  DelinoBrand,
  DelinoLogoMark,
  DelinoProduct,
  HostLanguageBanner,
  MOBILE_NAV_REGISTER_EVENT,
  MOBILE_NAV_TOGGLE_EVENT,
  resolveDelinoProduct,
} from "./app-shell.tsx";
import { Banner, BannerVariant } from "./banner.tsx";
import { DataTableRegion } from "./data-table.tsx";
import { EmptyState } from "./empty-state.tsx";
import { PageHeader } from "./page-header.tsx";
import { StatCard, StatGrid, StatTone } from "./stat-card.tsx";
import {
  block,
  css,
  effectiveDeclaration,
  findAtRuleBlock,
  findRuleBlock,
} from "./stylesheet-source.ts";

afterEach(cleanup);

describe("AppShell and suite primitives", () => {
  test("renders AppShell with DelinoBrand, AppSwitcher, and grouped AppSidebar", () => {
    const selected: string[] = [];
    render(
      <AppShell
        topBar={
          <AppTopBar
            left={
              <>
                <AppSwitcher
                  label="Switch Delino app"
                  groupLabel="Delino apps"
                  apps={[
                    {
                      id: "accounts",
                      name: "Accounts",
                      href: "https://accounts.delino.io",
                      current: true,
                    },
                    {
                      id: "ownsand",
                      name: "OwnSand",
                      description: "Devices and sandboxes",
                      href: "https://ownsand.delino.io",
                    },
                  ]}
                  onSelectApp={(app) => selected.push(app.id)}
                />
                <DelinoBrand product="Accounts" />
              </>
            }
            right={<span>Right actions</span>}
          />
        }
        sidebar={
          <AppSidebar aria-label="Navigation">
            <AppSidebarGroup label="Account">
              <li>
                <a href="/" aria-current="page">
                  Home
                </a>
              </li>
            </AppSidebarGroup>
          </AppSidebar>
        }
      >
        <PageHeader
          title="Delino Accounts"
          description="Shared billing accounts"
          action={<button type="button">Create</button>}
        />
        <StatGrid>
          <StatCard label="Balance" value="$412.80" tone={StatTone.Success} />
        </StatGrid>
        <Banner
          variant={BannerVariant.Danger}
          role="alert"
          title="Action required"
        >
          Link a billing account.
        </Banner>
        <DataTableRegion aria-label="Usage table">
          <table>
            <tbody>
              <tr>
                <td>OwnSand</td>
              </tr>
            </tbody>
          </table>
        </DataTableRegion>
        <EmptyState title="Nothing here" description="Try another filter." />
      </AppShell>,
    );

    expect(
      screen.getByRole("heading", { level: 1, name: "Delino Accounts" }),
    ).toBeDefined();
    expect(
      screen.getByRole("navigation", { name: "Navigation" }),
    ).toBeDefined();
    expect(screen.getByRole("region", { name: "Usage table" })).toBeDefined();
    expect(screen.getByRole("alert")).toBeDefined();
    expect(screen.getByText("Nothing here")).toBeDefined();

    fireEvent.click(screen.getByRole("button", { name: "Switch Delino app" }));
    const currentAppItem = screen.getByRole("menuitem", { name: /Accounts/ });
    const otherAppItem = screen.getByRole("menuitem", { name: /OwnSand/ });
    expect(currentAppItem.getAttribute("aria-current")).toBe("true");
    expect(
      currentAppItem
        .querySelector(".dui-app-switcher-dot")
        ?.getAttribute("aria-hidden"),
    ).toBe("true");
    expect(otherAppItem.getAttribute("aria-current")).toBeNull();
    fireEvent.click(otherAppItem);
    expect(selected).toEqual(["ownsand"]);
  });

  test("includes standalone AppShell main padding within its declared width", () => {
    render(
      <AppShell topBar={<AppTopBar left={<DelinoBrand />} />}>
        <p>Standalone content</p>
      </AppShell>,
    );

    const main = screen.getByRole("main");
    expect(main.classList.contains("dui-app-main")).toBe(true);
    expect(main.classList.contains("dui-app-main-standalone")).toBe(true);
    expect(
      effectiveDeclaration(block(".dui-app-main-standalone"), "box-sizing"),
    ).toBe("border-box");
  });

  test("uses full-width desktop layout containers while preserving narrow content caps", () => {
    expect(effectiveDeclaration(block(".dui-app-body"), "max-width")).toBe(
      "none",
    );
    expect(effectiveDeclaration(block(".dui-app-main"), "max-width")).toBe(
      "none",
    );
    expect(effectiveDeclaration(block(".dui-host-banner"), "max-width")).toBe(
      "none",
    );
    expect(
      effectiveDeclaration(block(".dui-app-main-narrow"), "max-width"),
    ).toBe("780px");
  });

  test("renders service-specific vector marks with unique SVG defs across all products", () => {
    const products = Object.values(DelinoProduct);
    const { container } = render(
      <div>
        {products.map((product) => (
          <DelinoLogoMark key={product} product={product} />
        ))}
        <DelinoBrand product="OwnSand" />
        <DelinoBrand product="Console" />
      </div>,
    );

    const marks = [...container.querySelectorAll("svg.dui-brand-mark")];
    expect(marks.length).toBe(products.length + 2);
    expect(marks.map((node) => node.getAttribute("data-product"))).toEqual([
      ...products,
      DelinoProduct.OwnSand,
      DelinoProduct.Console,
    ]);

    const defsIds = [...container.querySelectorAll("defs [id]")].map((node) =>
      node.getAttribute("id"),
    );
    expect(defsIds.length).toBeGreaterThan(0);
    expect(new Set(defsIds).size).toBe(defsIds.length);
  });

  test("resolves inherited object keys and unknown names to the Delino product", () => {
    for (const name of [
      "constructor",
      "__proto__",
      "  Constructor  ",
      "toString",
      "valueOf",
      "hasOwnProperty",
      "bogus",
      "",
    ]) {
      expect(resolveDelinoProduct(name)).toBe(DelinoProduct.Delino);
    }

    expect(resolveDelinoProduct("Lino")).toBe(DelinoProduct.Lino);
    expect(resolveDelinoProduct("gateway-cloud")).toBe(DelinoProduct.Gateway);
    expect(resolveDelinoProduct("  DELINO CONSOLE  ")).toBe(
      DelinoProduct.Console,
    );
    for (const product of Object.values(DelinoProduct)) {
      expect(resolveDelinoProduct(product)).toBe(product);
    }

    // Each static render starts `useId()` over, so equal marks give equal markup.
    const fallback = renderToStaticMarkup(<DelinoLogoMark />);
    for (const name of ["constructor", "__proto__"]) {
      const markup = renderToStaticMarkup(<DelinoLogoMark product={name} />);
      expect(markup).toContain('data-product="delino"');
      expect(markup).toBe(fallback);
    }
  });

  test("opens AppSidebar in a slide-in Drawer on compact viewports (<= 900px) when opted in", async () => {
    using _matchMedia = rs
      .spyOn(window, "matchMedia")
      .mockImplementation((query: string) => ({
        matches: query === "(max-width: 900px)",
        media: query,
        onchange: null,
        addListener: () => {},
        removeListener: () => {},
        addEventListener: () => {},
        removeEventListener: () => {},
        dispatchEvent: () => false,
      }));

    const { container } = render(
      <AppShell
        mobileNavDrawer
        topBar={
          <AppTopBar
            menuLabel="Open menu"
            closeMenuLabel="Close menu"
            left={<DelinoBrand product="Console" />}
          />
        }
        sidebar={
          <AppSidebar
            aria-label="Console navigation"
            closeLabel="Close menu"
            footer={<button type="button">Create organization</button>}
          >
            <AppSidebarGroup label="Products">
              <li>
                <a href="/studio/ownsand" onClick={(e) => e.preventDefault()}>
                  OwnSand
                </a>
              </li>
            </AppSidebarGroup>
          </AppSidebar>
        }
      >
        <p>Main content</p>
      </AppShell>,
    );

    expect(
      container
        .querySelector(".dui-app-shell")
        ?.getAttribute("data-mobile-nav"),
    ).toBe("drawer");
    const trigger = screen.getByRole("button", { name: "Open menu" });
    expect(trigger.getAttribute("aria-expanded")).toBe("false");
    expect(screen.queryByRole("link", { name: "OwnSand" })).toBeNull();

    fireEvent.click(trigger);

    const link = await screen.findByRole("link", { name: "OwnSand" });
    expect(screen.getByText("Products")).toBeDefined();
    expect(
      screen.getByRole("button", { name: "Create organization" }),
    ).toBeDefined();

    fireEvent.click(link);
    await waitFor(() =>
      expect(screen.queryByRole("link", { name: "OwnSand" })).toBeNull(),
    );
  });

  test("closes the compact AppSidebar drawer for a navigation choice but not for a sidebar action", async () => {
    using _matchMedia = rs
      .spyOn(window, "matchMedia")
      .mockImplementation((query: string) => ({
        matches: query === "(max-width: 900px)",
        media: query,
        onchange: null,
        addListener: () => {},
        removeListener: () => {},
        addEventListener: () => {},
        removeEventListener: () => {},
        dispatchEvent: () => false,
      }));
    const chosen: string[] = [];

    render(
      <AppShell
        mobileNavDrawer
        topBar={<AppTopBar menuLabel="Open menu" closeMenuLabel="Close menu" />}
        sidebar={
          <AppSidebar aria-label="Console navigation" closeLabel="Close menu">
            <AppSidebarGroup label="Products">
              <li>
                <button type="button" onClick={() => chosen.push("choice")}>
                  OwnSand
                </button>
              </li>
            </AppSidebarGroup>
            <button type="button" onClick={() => chosen.push("action")}>
              Load more
            </button>
          </AppSidebar>
        }
      >
        <p>Main content</p>
      </AppShell>,
    );

    const trigger = screen.getByRole("button", { name: "Open menu" });
    fireEvent.click(trigger);
    const drawer = await screen.findByRole("dialog", {
      name: "Console navigation",
    });
    fireEvent.click(within(drawer).getByRole("button", { name: "Load more" }));
    expect(chosen).toEqual(["action"]);
    expect(
      screen.getByRole("dialog", { name: "Console navigation" }),
    ).toBeTruthy();
    expect(trigger.getAttribute("aria-expanded")).toBe("true");

    fireEvent.click(within(drawer).getByRole("button", { name: "OwnSand" }));
    await waitFor(() =>
      expect(
        screen.queryByRole("dialog", { name: "Console navigation" }),
      ).toBeNull(),
    );
    expect(chosen).toEqual(["action", "choice"]);
  });

  test("closes the compact AppSidebar drawer on history navigation and returns focus to the trigger", async () => {
    using _matchMedia = rs
      .spyOn(window, "matchMedia")
      .mockImplementation((query: string) => ({
        matches: query === "(max-width: 900px)",
        media: query,
        onchange: null,
        addListener: () => {},
        removeListener: () => {},
        addEventListener: () => {},
        removeEventListener: () => {},
        dispatchEvent: () => false,
      }));

    render(
      <AppShell
        mobileNavDrawer
        topBar={<AppTopBar menuLabel="Open menu" closeMenuLabel="Close menu" />}
        sidebar={
          <AppSidebar aria-label="Console navigation" closeLabel="Close menu">
            <AppSidebarGroup label="Products">
              <li>
                <a href="/studio/ownsand">OwnSand</a>
              </li>
            </AppSidebarGroup>
          </AppSidebar>
        }
      >
        <p>Main content</p>
      </AppShell>,
    );

    const trigger = screen.getByRole("button", { name: "Open menu" });
    trigger.focus();
    fireEvent.click(trigger);
    await screen.findByRole("link", { name: "OwnSand" });

    act(() => {
      window.dispatchEvent(new PopStateEvent("popstate"));
    });

    await waitFor(() =>
      expect(screen.queryByRole("link", { name: "OwnSand" })).toBeNull(),
    );
    expect(trigger.getAttribute("aria-expanded")).toBe("false");
    await waitFor(() => expect(document.activeElement).toBe(trigger));
  });

  test("keeps the compact AppSidebar drawer closed after a desktop round trip", async () => {
    let compact = true;
    const listeners = new Set<EventListener>();
    using _matchMedia = rs
      .spyOn(window, "matchMedia")
      .mockImplementation((query: string) => ({
        get matches() {
          return compact && query === "(max-width: 900px)";
        },
        media: query,
        onchange: null,
        addListener: () => {},
        removeListener: () => {},
        addEventListener: (_type: string, listener: EventListener) => {
          listeners.add(listener);
        },
        removeEventListener: (_type: string, listener: EventListener) => {
          listeners.delete(listener);
        },
        dispatchEvent: () => false,
      }));
    const resize = (next: boolean) => {
      act(() => {
        compact = next;
        for (const listener of listeners) listener(new Event("change"));
      });
    };

    render(
      <AppShell
        mobileNavDrawer
        topBar={<AppTopBar menuLabel="Open menu" closeMenuLabel="Close menu" />}
        sidebar={
          <AppSidebar aria-label="Console navigation" closeLabel="Close menu">
            <AppSidebarGroup label="Products">
              <li>
                <a href="/studio/ownsand">OwnSand</a>
              </li>
            </AppSidebarGroup>
          </AppSidebar>
        }
      >
        <p>Main content</p>
      </AppShell>,
    );

    fireEvent.click(screen.getByRole("button", { name: "Open menu" }));
    await screen.findByRole("link", { name: "OwnSand" });

    // The desktop layout replaces the drawer with the inline sidebar.
    resize(false);
    expect(screen.getByRole("link", { name: "OwnSand" })).toBeDefined();

    resize(true);
    await waitFor(() =>
      expect(screen.queryByRole("link", { name: "OwnSand" })).toBeNull(),
    );
    expect(
      screen
        .getByRole("button", { name: "Open menu" })
        .getAttribute("aria-expanded"),
    ).toBe("false");
  });

  test("keeps AppSidebar inline at <= 900px by default and when topBar is omitted without a shared provider", () => {
    using _matchMedia = rs
      .spyOn(window, "matchMedia")
      .mockImplementation((query: string) => ({
        matches: query === "(max-width: 900px)",
        media: query,
        onchange: null,
        addListener: () => {},
        removeListener: () => {},
        addEventListener: () => {},
        removeEventListener: () => {},
        dispatchEvent: () => false,
      }));

    // Existing apps using AppShell without mobileNavDrawer keep the inline sidebar.
    const defaultView = render(
      <AppShell
        topBar={<AppTopBar left={<DelinoBrand product="Accounts" />} />}
        sidebar={
          <AppSidebar aria-label="Accounts navigation">
            <AppSidebarGroup>
              <li>
                <a href="/members">Members</a>
              </li>
            </AppSidebarGroup>
          </AppSidebar>
        }
      >
        <p>Main content</p>
      </AppShell>,
    );
    expect(
      defaultView.container
        .querySelector(".dui-app-shell")
        ?.getAttribute("data-mobile-nav"),
    ).toBeNull();
    expect(screen.getByRole("link", { name: "Members" })).toBeDefined();
    expect(
      screen.queryByRole("button", { name: "Open navigation menu" }),
    ).toBeNull();
    cleanup();

    // Embedded products with topBar={null} never trap their sidebar in an openerless drawer.
    const embeddedView = render(
      <AppShell
        mobileNavDrawer
        topBar={null}
        sidebar={
          <AppSidebar aria-label="Embedded navigation">
            <AppSidebarGroup>
              <li>
                <a href="/sandboxes">Sandboxes</a>
              </li>
            </AppSidebarGroup>
          </AppSidebar>
        }
      >
        <p>Embedded content</p>
      </AppShell>,
    );
    expect(
      embeddedView.container
        .querySelector(".dui-app-shell")
        ?.getAttribute("data-mobile-nav"),
    ).toBeNull();
    expect(screen.getByRole("link", { name: "Sandboxes" })).toBeDefined();
  });

  test.each([
    {
      hostLabel: undefined,
      sidebarLabel: undefined,
      expectedLabel: "Close navigation menu",
    },
    {
      hostLabel: "Navigationsmenü schließen",
      sidebarLabel: undefined,
      expectedLabel: "Navigationsmenü schließen",
    },
    {
      hostLabel: "Navigationsmenü schließen",
      sidebarLabel: "Close product menu",
      expectedLabel: "Close product menu",
    },
  ])(
    "connects an embedded AppShell to its host and names the close button $expectedLabel",
    async ({ hostLabel, sidebarLabel, expectedLabel }) => {
      using _matchMedia = rs
        .spyOn(window, "matchMedia")
        .mockImplementation((query: string) => ({
          matches: query === "(max-width: 900px)",
          media: query,
          onchange: null,
          addListener: () => {},
          removeListener: () => {},
          addEventListener: () => {},
          removeEventListener: () => {},
          dispatchEvent: () => false,
        }));

      const { container } = render(
        <AppShellNavProvider sidebarCloseLabel={hostLabel}>
          <AppTopBar
            menuLabel="Open product menu"
            left={<DelinoBrand product="Console" />}
          />
          <AppShell
            topBar={null}
            sidebar={
              <AppSidebar
                aria-label="Embedded product navigation"
                closeLabel={sidebarLabel}
              >
                <AppSidebarGroup label="Compute">
                  <li>
                    <a href="/sandboxes" onClick={(e) => e.preventDefault()}>
                      Sandboxes
                    </a>
                  </li>
                </AppSidebarGroup>
              </AppSidebar>
            }
          >
            <p>Product body</p>
          </AppShell>
        </AppShellNavProvider>,
      );

      expect(
        container
          .querySelector(".dui-app-shell")
          ?.getAttribute("data-mobile-nav"),
      ).toBe("drawer");
      expect(screen.queryByRole("link", { name: "Sandboxes" })).toBeNull();
      fireEvent.click(
        screen.getByRole("button", { name: "Open product menu" }),
      );
      expect(
        await screen.findByRole("link", { name: "Sandboxes" }),
      ).toBeDefined();
      const drawer = screen.getByRole("dialog", {
        name: "Embedded product navigation",
      });
      expect(
        within(drawer).getByRole("button", {
          name: expectedLabel,
        }),
      ).toBeDefined();
    },
  );

  test("bridges external mobile navigation registration and toggle events", () => {
    using _matchMedia = rs
      .spyOn(window, "matchMedia")
      .mockImplementation((query: string) => ({
        matches: query === "(max-width: 900px)",
        media: query,
        onchange: null,
        addListener: () => {},
        removeListener: () => {},
        addEventListener: () => {},
        removeEventListener: () => {},
        dispatchEvent: () => false,
      }));

    let toggles = 0;
    const onToggle = () => {
      toggles += 1;
    };
    window.addEventListener(MOBILE_NAV_TOGGLE_EVENT, onToggle);

    try {
      render(
        <AppShellNavProvider>
          <AppTopBar menuLabel="Open product menu" left={<DelinoBrand />} />
        </AppShellNavProvider>,
      );

      expect(
        screen.queryByRole("button", { name: "Open product menu" }),
      ).toBeNull();

      act(() => {
        window.dispatchEvent(
          new CustomEvent(MOBILE_NAV_REGISTER_EVENT, {
            detail: { active: true },
          }),
        );
      });

      const trigger = screen.getByRole("button", { name: "Open product menu" });
      fireEvent.click(trigger);
      expect(toggles).toBe(1);

      act(() => {
        window.dispatchEvent(
          new CustomEvent(MOBILE_NAV_REGISTER_EVENT, {
            detail: { active: false },
          }),
        );
      });
      expect(
        screen.queryByRole("button", { name: "Open product menu" }),
      ).toBeNull();
    } finally {
      window.removeEventListener(MOBILE_NAV_TOGGLE_EVENT, onToggle);
    }
  });

  test("acknowledges a product that registers after the host is ready", () => {
    render(
      <AppShellNavProvider>
        <p>Host content</p>
      </AppShellNavProvider>,
    );

    const register = (active: boolean) => {
      const event = new CustomEvent(MOBILE_NAV_REGISTER_EVENT, {
        detail: { active },
        cancelable: true,
      });
      act(() => {
        window.dispatchEvent(event);
      });
      return event.defaultPrevented;
    };
    expect(register(true)).toBe(true);
    expect(register(false)).toBe(false);
  });

  test("preserves wrapping on AppTopBar by default and opts into compactSingleRow", () => {
    const defaultBar = render(
      <AppTopBar left={<DelinoBrand product="Accounts" />} />,
    );
    expect(
      defaultBar.container
        .querySelector("header")
        ?.classList.contains("dui-topbar-compact-single-row"),
    ).toBe(false);
    cleanup();

    const compactBar = render(
      <AppTopBar compactSingleRow left={<DelinoBrand product="Console" />} />,
    );
    expect(
      compactBar.container
        .querySelector("header")
        ?.classList.contains("dui-topbar-compact-single-row"),
    ).toBe(true);

    expect(effectiveDeclaration(block(".dui-topbar"), "flex-wrap")).toBe(
      "wrap",
    );
    const compact900 = findAtRuleBlock(css, "@media (max-width: 900px)");
    expect(compact900).not.toBeNull();
    expect(findRuleBlock(compact900 ?? "", ".dui-topbar")).toBeNull();
    expect(
      effectiveDeclaration(
        findRuleBlock(
          compact900 ?? "",
          ".dui-topbar.dui-topbar-compact-single-row",
        ) ?? "",
        "flex-wrap",
      ),
    ).toBe("nowrap");
  });

  test("scrolls an AppTopBar at least as tall as the viewport away with the page", () => {
    const observers: Array<() => void> = [];
    class StubResizeObserver {
      constructor(callback: ResizeObserverCallback) {
        observers.push(() => callback([], {} as ResizeObserver));
      }
      observe() {}
      unobserve() {}
      disconnect() {}
    }
    const original = {
      resize: globalThis.ResizeObserver,
      rect: HTMLElement.prototype.getBoundingClientRect,
      innerHeight: window.innerHeight,
    };
    let barHeight = 219;
    globalThis.ResizeObserver =
      StubResizeObserver as unknown as typeof ResizeObserver;
    HTMLElement.prototype.getBoundingClientRect = () =>
      new DOMRect(0, 0, 320, barHeight);
    Object.defineProperty(window, "innerHeight", {
      configurable: true,
      writable: true,
      value: 180,
    });
    try {
      render(<AppTopBar left={<DelinoBrand product="Accounts" />} />);
      const header = document.querySelector<HTMLElement>(".dui-topbar")!;
      const publishedHeight = () =>
        document.documentElement.style.getPropertyValue("--topbar-height");
      expect(header.hasAttribute("data-overflows-viewport")).toBe(true);
      expect(publishedHeight()).toBe("0px");

      barHeight = 120;
      act(() => observers.forEach((notify) => notify()));
      expect(header.hasAttribute("data-overflows-viewport")).toBe(false);
      expect(publishedHeight()).toBe("120px");

      barHeight = 219;
      Object.defineProperty(window, "innerHeight", {
        configurable: true,
        writable: true,
        value: 240,
      });
      act(() => {
        window.dispatchEvent(new Event("resize"));
      });
      expect(header.hasAttribute("data-overflows-viewport")).toBe(false);
      expect(publishedHeight()).toBe("219px");

      Object.defineProperty(window, "innerHeight", {
        configurable: true,
        writable: true,
        value: 180,
      });
      act(() => {
        window.dispatchEvent(new Event("resize"));
      });
      expect(header.hasAttribute("data-overflows-viewport")).toBe(true);
      expect(publishedHeight()).toBe("0px");

      expect(block(".dui-topbar")).toContain("position: sticky");
      expect(block(".dui-topbar[data-overflows-viewport]")).toContain(
        "position: static",
      );
    } finally {
      globalThis.ResizeObserver = original.resize;
      HTMLElement.prototype.getBoundingClientRect = original.rect;
      Object.defineProperty(window, "innerHeight", {
        configurable: true,
        writable: true,
        value: original.innerHeight,
      });
    }
  });

  test("renders AppSidebarContextHeader with product mark, subtitle and trailing slot", () => {
    const { container } = render(
      <AppSidebarContextHeader
        product={DelinoProduct.SandRun}
        title="SandRun"
        subtitle="Studio · /orgs/studio"
        trailing={<span>Owner</span>}
      />,
    );

    expect(container.querySelector('[data-product="sandrun"]')).not.toBeNull();
    expect(screen.getByText("SandRun")).toBeDefined();
    expect(screen.getByText("Studio · /orgs/studio")).toBeDefined();
    expect(screen.getByText("Owner")).toBeDefined();
  });

  test("renders HostLanguageBanner with alert role and retry action", () => {
    let retries = 0;
    const { container } = render(
      <HostLanguageBanner
        message="Could not load Korean."
        retryLabel="Retry"
        onRetry={() => {
          retries += 1;
        }}
      />,
    );

    const alert = screen.getByRole("alert");
    expect(alert.classList.contains("host-language-failed")).toBe(true);
    expect(alert.textContent).toContain("Could not load Korean.");
    expect(container.querySelector(".dui-host-banner")).not.toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(retries).toBe(1);
  });

  test("shows a loading status and ignores repeat retries until retry settles", async () => {
    let finish: () => void = () => {};
    // Workaround: the console tsconfig lib is ES2023, which lacks
    // Promise.withResolvers. Remove this wrapper when the lib includes ES2024.
    const onRetry = rs.fn(
      () =>
        new Promise<void>((resolve) => {
          finish = resolve;
        }),
    );
    render(
      <HostLanguageBanner
        message="Could not load Korean."
        retryLabel="Retry"
        pendingAnnouncement="Loading…"
        onRetry={onRetry}
      />,
    );

    const retry = screen.getByRole("button", { name: "Retry" });
    fireEvent.click(retry);
    fireEvent.click(retry);
    expect(onRetry).toHaveBeenCalledTimes(1);
    expect(retry.getAttribute("aria-busy")).toBe("true");
    expect(retry.getAttribute("aria-disabled")).toBe("true");
    const status = screen.getByRole("status");
    expect(status.getAttribute("aria-busy")).toBe("true");
    expect(status.textContent).toContain("Loading…");
    expect(screen.queryByRole("alert")).toBeNull();

    await act(async () => {
      finish();
    });
    expect(screen.queryByRole("status")).toBeNull();
    expect(screen.getByRole("alert").textContent).toContain(
      "Could not load Korean.",
    );
    expect(retry.hasAttribute("aria-busy")).toBe(false);
  });

  test("renders AppShellSkeleton with two-column and standalone variants", () => {
    const { container, rerender } = render(
      <AppShellSkeleton label="Loading workspace" />,
    );
    const status = screen.getByRole("status", { name: "Loading workspace" });
    expect(status.getAttribute("aria-busy")).toBe("true");
    expect(
      container.querySelector(".dui-shell-skeleton-sidebar"),
    ).not.toBeNull();
    expect(container.querySelector(".dui-shell-skeleton-main")).not.toBeNull();

    rerender(<AppShellSkeleton label="Loading page" sidebar={false} />);
    expect(container.querySelector(".dui-shell-skeleton-sidebar")).toBeNull();
    expect(
      container
        .querySelector(".dui-shell-skeleton")
        ?.classList.contains("dui-app-main-standalone"),
    ).toBe(true);
  });

  test("caps fixed-width AppShellSkeleton placeholders to their container width", () => {
    const { container, rerender } = render(
      <AppShellSkeleton label="Loading workspace" />,
    );

    const assertBoundedPlaceholders = () => {
      const main = container.querySelector(".dui-shell-skeleton-main");
      expect(main).not.toBeNull();
      const directPlaceholders = [...(main?.children ?? [])].filter((el) =>
        el.classList.contains("dui-skeleton"),
      ) as HTMLElement[];
      const fixedWidthPlaceholders = directPlaceholders.filter(
        (el) => el.style.width !== "",
      );
      expect(fixedWidthPlaceholders.map((el) => el.style.width)).toEqual([
        "220px",
        "320px",
      ]);
      expect(fixedWidthPlaceholders.map((el) => el.style.maxWidth)).toEqual([
        "100%",
        "100%",
      ]);
    };

    assertBoundedPlaceholders();
    rerender(<AppShellSkeleton label="Loading page" sidebar={false} />);
    assertBoundedPlaceholders();

    expect(
      effectiveDeclaration(
        block(".dui-shell-skeleton-main .dui-skeleton"),
        "max-width",
      ),
    ).toBe("100%");
    expect(
      effectiveDeclaration(
        block(".dui-shell-skeleton-grid"),
        "grid-template-columns",
      ),
    ).toBe("repeat(auto-fit, minmax(min(190px, 100%), 1fr))");
  });
});
