// SPDX-License-Identifier: Apache-2.0
import { afterEach, describe, expect, rs, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  waitFor,
} from "@testing-library/react";
import * as React from "react";
import { hydrateRoot } from "react-dom/client";
import { renderToString } from "react-dom/server";
import { Tabs, TabsList, TabsPanel, TabsTab } from "./tabs.tsx";

afterEach(() => {
  cleanup();
  document.body.replaceChildren();
});

/** The panel setup of one fixture. */
enum PanelSetup {
  /** Only the selected panel is in the page. */
  Default = "default",
  /** The root keeps every panel findable, so every panel is in the page. */
  RootHiddenUntilFound = "root-hidden-until-found",
  /** Panel B stays mounted while it is not selected. */
  PanelKeepMounted = "panel-keep-mounted",
}

type FindablePanelOptions = {
  rootFindable?: boolean;
  panelFindable?: boolean;
  panelKeepMounted?: boolean;
};

function FindableFixture({
  rootFindable,
  panelFindable,
  panelKeepMounted,
}: FindablePanelOptions) {
  return (
    <Tabs defaultValue="a" hiddenUntilFound={rootFindable}>
      <TabsList aria-label="Findable fixture">
        <TabsTab value="a">A</TabsTab>
        <TabsTab value="b">B</TabsTab>
      </TabsList>
      <TabsPanel value="a">A details</TabsPanel>
      <TabsPanel
        value="b"
        keepMounted={panelKeepMounted}
        hiddenUntilFound={panelFindable}
      >
        B details
      </TabsPanel>
    </Tabs>
  );
}

function Fixture({ setup }: { setup: PanelSetup }) {
  return (
    <Tabs
      defaultValue="a"
      hiddenUntilFound={
        setup === PanelSetup.RootHiddenUntilFound ? true : undefined
      }
    >
      <TabsList aria-label="Fixture">
        <TabsTab value="a">A</TabsTab>
        <TabsTab value="b">B</TabsTab>
      </TabsList>
      <TabsPanel value="a">A details</TabsPanel>
      <TabsPanel value="b" keepMounted={setup === PanelSetup.PanelKeepMounted}>
        B details
      </TabsPanel>
    </Tabs>
  );
}

/** What one tab and the panel that names it report in the page. */
type TabLink = {
  controls: string | null;
  panelId: string | null;
  panelLabelledBy: string | null;
  tabId: string;
};

/**
 * Reads, for each tab, its `aria-controls` and `id` and the `id` and
 * `aria-labelledby` of the panel that names the tab as its label.
 */
function readLinks(container: Element) {
  const links: Record<string, TabLink> = {};
  for (const tab of container.querySelectorAll('[role="tab"]')) {
    const panel = container.querySelector(`[aria-labelledby="${tab.id}"]`);
    links[tab.textContent ?? ""] = {
      controls: tab.getAttribute("aria-controls"),
      panelId: panel?.getAttribute("id") ?? null,
      panelLabelledBy: panel?.getAttribute("aria-labelledby") ?? null,
      tabId: tab.id,
    };
  }
  return links;
}

/** Parses the server markup into a container, as a browser does. */
function serverRender(tree: React.ReactElement) {
  const container = document.createElement("div");
  document.body.append(container);
  container.innerHTML = renderToString(tree);
  return container;
}

/** Hydrates the server markup and collects what React reports. */
async function hydrate(container: HTMLElement, tree: React.ReactElement) {
  const reported: unknown[] = [];
  const logged = rs.spyOn(console, "error").mockImplementation((...args) => {
    reported.push(args);
  });
  let root!: ReturnType<typeof hydrateRoot>;
  await act(async () => {
    root = hydrateRoot(container, tree, {
      onRecoverableError: (error) => reported.push(error),
    });
  });
  logged.mockRestore();
  return { reported, unmount: () => act(() => root.unmount()) };
}

const SETUPS: Array<[PanelSetup, { a: boolean; b: boolean }]> = [
  [PanelSetup.Default, { a: true, b: false }],
  [PanelSetup.RootHiddenUntilFound, { a: true, b: true }],
  [PanelSetup.PanelKeepMounted, { a: true, b: true }],
];

describe.each(SETUPS)("Tabs server markup with %s", (setup, present) => {
  const tree = <Fixture setup={setup} />;

  test("points each tab at its panel when the panel is in the page", () => {
    const links = readLinks(serverRender(tree));

    for (const [title, hasPanel] of [
      ["A", present.a],
      ["B", present.b],
    ] as const) {
      const link = links[title];
      if (hasPanel) {
        expect(link?.panelId).toBeTruthy();
        expect(link?.controls).toBe(link?.panelId);
        expect(link?.panelLabelledBy).toBe(link?.tabId);
      } else {
        expect(link?.panelId).toBeNull();
        expect(link?.controls).toBeNull();
      }
    }
  });

  test("keeps the references through hydration without a mismatch", async () => {
    const container = serverRender(tree);
    const before = readLinks(container);
    const hydrated = await hydrate(container, tree);
    try {
      expect(hydrated.reported).toEqual([]);
      expect(readLinks(container)).toEqual(before);
    } finally {
      await hydrated.unmount();
    }
  });
});

describe("findable Tabs panel server markup", () => {
  test.each([
    ["the root option", { rootFindable: true }, "until-found"],
    ["the panel option", { panelFindable: true }, "until-found"],
    ["keepMounted alone", { panelKeepMounted: true }, ""],
    [
      "a panel opt-out",
      { rootFindable: true, panelFindable: false, panelKeepMounted: true },
      "",
    ],
  ] as const)(
    "preserves %s through hydration",
    async (_name, options, expectedHidden) => {
      const tree = <FindableFixture {...options} />;
      const container = serverRender(tree);
      const panel = container.querySelector('[role="tabpanel"]:last-of-type');
      expect(panel).not.toBeNull();
      expect(panel?.getAttribute("hidden")).toBe(expectedHidden);
      expect(
        container
          .querySelectorAll('[role="tabpanel"]')[0]
          ?.hasAttribute("hidden"),
      ).toBeFalsy();

      const hydrated = await hydrate(container, tree);
      try {
        expect(hydrated.reported).toEqual([]);
        expect(container.querySelector('[role="tabpanel"]:last-of-type')).toBe(
          panel,
        );
        expect(panel?.getAttribute("hidden")).toBe(expectedHidden);
      } finally {
        await hydrated.unmount();
      }
    },
  );

  test("leaves the default inactive panel unmounted", () => {
    const container = serverRender(<FindableFixture />);
    expect(container.querySelectorAll('[role="tabpanel"]')).toHaveLength(1);
    expect(container.textContent).not.toContain("B details");
  });

  test("selects a panel revealed by beforematch", async () => {
    const tree = <FindableFixture rootFindable />;
    const container = serverRender(tree);
    const panelB = container.querySelector('[role="tabpanel"]:last-of-type');
    const panelA = container.querySelector('[role="tabpanel"]');
    const hydrated = await hydrate(container, tree);
    try {
      expect(hydrated.reported).toEqual([]);
      await act(async () => {
        fireEvent(panelB!, new Event("beforematch", { bubbles: true }));
      });
      await waitFor(() => {
        expect(
          container
            .querySelector('[role="tab"]:last-of-type')
            ?.getAttribute("aria-selected"),
        ).toBe("true");
        expect(panelB?.hasAttribute("hidden")).toBe(false);
      });
      expect(container.querySelector('[role="tabpanel"]:last-of-type')).toBe(
        panelB,
      );
      await waitFor(() => {
        expect(panelA?.getAttribute("hidden")).toBe("until-found");
      });
    } finally {
      await hydrated.unmount();
    }
  });
});

describe("Tabs references after hydration", () => {
  test("follows the panel that mounts and unmounts", async () => {
    const tree = <Fixture setup={PanelSetup.Default} />;
    const container = serverRender(tree);
    const hydrated = await hydrate(container, tree);
    try {
      expect(hydrated.reported).toEqual([]);
      const tabB = container.querySelector('[role="tab"]:last-of-type');
      expect(tabB?.textContent).toBe("B");
      await act(async () => {
        fireEvent.click(tabB!);
      });

      await waitFor(() => {
        const links = readLinks(container);
        expect(links.A?.panelId).toBeNull();
        expect(links.A?.controls).toBeNull();
      });
      const links = readLinks(container);
      expect(tabB?.getAttribute("aria-selected")).toBe("true");
      expect(links.B?.panelId).toBeTruthy();
      expect(links.B?.controls).toBe(links.B?.panelId);
    } finally {
      await hydrated.unmount();
    }
  });
});

describe("Tabs with one-shot iterable children", () => {
  test("keeps panels and tab references through StrictMode and rerenders", () => {
    function* panels() {
      yield (
        <TabsPanel key="a" value="a">
          A details
        </TabsPanel>
      );
      yield (
        <div key="b-host">
          <TabsPanel value="b" keepMounted>
            B details
          </TabsPanel>
        </div>
      );
    }

    const children = panels();
    const tree = () => (
      <React.StrictMode>
        <Tabs defaultValue="a">
          <TabsList aria-label="Iterable fixture">
            <TabsTab value="a">A</TabsTab>
            <TabsTab value="b">B</TabsTab>
          </TabsList>
          {children}
        </Tabs>
      </React.StrictMode>
    );
    const { container, rerender } = render(tree());
    const assertPanels = () => {
      const links = readLinks(container);
      expect(container.querySelectorAll('[role="tabpanel"]')).toHaveLength(2);
      expect(container.textContent).toContain("A details");
      expect(container.textContent).toContain("B details");
      expect(links.A?.controls).toBe(links.A?.panelId);
      expect(links.B?.controls).toBe(links.B?.panelId);
    };

    assertPanels();
    rerender(tree());
    assertPanels();
  });

  test("reads reusable iterables again on a later render", () => {
    const panels = new Set<React.ReactNode>([
      <TabsPanel key="a" value="a">
        A details
      </TabsPanel>,
    ]);
    const tree = () => (
      <Tabs defaultValue="a">
        <TabsList aria-label="Reusable iterable fixture">
          <TabsTab value="a">A</TabsTab>
          <TabsTab value="b">B</TabsTab>
        </TabsList>
        {panels}
      </Tabs>
    );
    const { container, rerender } = render(tree());
    expect(container.textContent).toContain("A details");

    panels.add(
      <TabsPanel key="b" value="b" keepMounted>
        B details
      </TabsPanel>,
    );
    rerender(tree());

    expect(container.textContent).toContain("B details");
    expect(readLinks(container).B?.controls).toBe(
      readLinks(container).B?.panelId,
    );
  });
});

describe("Tabs server markup without a visible panel declaration", () => {
  test("leaves a tab without a panel unreferenced even when it is selected", () => {
    const container = serverRender(
      <Tabs defaultValue="a">
        <TabsList aria-label="Fixture">
          <TabsTab value="a">A</TabsTab>
          <TabsTab value="b">B</TabsTab>
        </TabsList>
        <TabsPanel value="b">B details</TabsPanel>
      </Tabs>,
    );
    expect(readLinks(container).A?.controls).toBeNull();
    expect(readLinks(container).B?.controls).toBeNull();
  });

  test("finds panels inside elements and fragments but not inside a nested Tabs", () => {
    const container = serverRender(
      <Tabs defaultValue="a">
        <TabsList aria-label="Outer">
          <TabsTab value="a">A</TabsTab>
          <TabsTab value="b">B</TabsTab>
        </TabsList>
        <div>
          <>
            <TabsPanel value="a">
              A details
              <Tabs defaultValue="b">
                <TabsList aria-label="Inner">
                  <TabsTab value="b">Inner B</TabsTab>
                </TabsList>
                <TabsPanel value="b" keepMounted>
                  Inner details
                </TabsPanel>
              </Tabs>
            </TabsPanel>
          </>
        </div>
      </Tabs>,
    );
    const links = readLinks(container);
    expect(links.A?.controls).toBe(links.A?.panelId);
    expect(links.A?.controls).toBeTruthy();
    // The nested panel does not make the outer tab B point at a panel.
    expect(links.B?.controls).toBeNull();
    expect(links["Inner B"]?.controls).toBe(links["Inner B"]?.panelId);
    expect(links["Inner B"]?.controls).toBeTruthy();
  });

  test("does not declare a panel that a component decides not to render", async () => {
    function Conditional({
      visible,
      children,
    }: {
      visible: boolean;
      children: React.ReactNode;
    }) {
      return visible ? children : null;
    }
    const tree = (
      <Tabs defaultValue="a">
        <TabsList aria-label="Fixture">
          <TabsTab value="a">A</TabsTab>
          <TabsTab value="b">B</TabsTab>
        </TabsList>
        <Conditional visible={false}>
          <TabsPanel value="a">A details</TabsPanel>
        </Conditional>
        <TabsPanel value="b">B details</TabsPanel>
      </Tabs>
    );
    const container = serverRender(tree);
    const links = readLinks(container);
    expect(links.A?.panelId).toBeNull();
    expect(links.A?.controls).toBeNull();
    const hydrated = await hydrate(container, tree);
    try {
      expect(hydrated.reported).toEqual([]);
      expect(readLinks(container).A?.controls).toBeNull();
    } finally {
      await hydrated.unmount();
    }
  });

  test("renders and declares panels from a one-shot iterable of children", async () => {
    function* panels() {
      yield (
        <TabsPanel key="a" value="a">
          A details
        </TabsPanel>
      );
      yield (
        <TabsPanel key="b" value="b" keepMounted>
          B details
        </TabsPanel>
      );
    }
    const tree = () => (
      <Tabs defaultValue="a">
        <TabsList aria-label="Fixture">
          <TabsTab value="a">A</TabsTab>
          <TabsTab value="b">B</TabsTab>
        </TabsList>
        <div>{panels() as unknown as React.ReactNode}</div>
      </Tabs>
    );
    const container = serverRender(tree());
    const links = readLinks(container);
    expect(links.A?.panelId).toBeTruthy();
    expect(links.A?.controls).toBe(links.A?.panelId);
    expect(links.B?.panelId).toBeTruthy();
    expect(links.B?.controls).toBe(links.B?.panelId);
    const direct = serverRender(
      <Tabs defaultValue="a">
        <TabsList aria-label="Direct">
          <TabsTab value="a">A</TabsTab>
        </TabsList>
        {panels() as unknown as React.ReactNode}
      </Tabs>,
    );
    expect(readLinks(direct).A?.panelId).toBeTruthy();
    expect(readLinks(direct).A?.controls).toBe(readLinks(direct).A?.panelId);
  });

  test("adds the reference after hydration for a panel that a component renders", async () => {
    // The server cannot see inside a component, so the reference of a panel
    // that a component renders appears once the panel mounts in the browser.
    function Panels() {
      return (
        <>
          <TabsPanel value="a">A details</TabsPanel>
          <TabsPanel value="b" keepMounted>
            B details
          </TabsPanel>
        </>
      );
    }
    const tree = (
      <Tabs defaultValue="a">
        <TabsList aria-label="Fixture">
          <TabsTab value="a">A</TabsTab>
          <TabsTab value="b">B</TabsTab>
        </TabsList>
        <Panels />
      </Tabs>
    );
    const container = serverRender(tree);
    const hydrated = await hydrate(container, tree);
    try {
      expect(hydrated.reported).toEqual([]);
      await waitFor(() => {
        const links = readLinks(container);
        expect(links.A?.controls).toBe(links.A?.panelId);
        expect(links.B?.controls).toBe(links.B?.panelId);
      });
      expect(readLinks(container).A?.controls).toBeTruthy();
      expect(readLinks(container).B?.controls).toBeTruthy();
    } finally {
      await hydrated.unmount();
    }
  });
});
