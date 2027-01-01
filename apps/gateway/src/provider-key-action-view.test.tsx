// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, expect, rs, test } from "@rstest/core";
import {
  act,
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { Console } from "./console";
import { rememberSession, type Values } from "./operations";

const never = "0001-01-01T00:00:00Z";

function key(Name: string, Provider: string): Values {
  return {
    Name,
    Provider,
    Status: {
      Mask: "********",
      LastAttempt: never,
      LastSuccess: never,
      Verified: false,
    },
    Block: null,
  };
}

class FakeResizeObserver implements ResizeObserver {
  static instances: FakeResizeObserver[] = [];
  targets: Element[] = [];

  constructor(readonly callback: ResizeObserverCallback) {
    FakeResizeObserver.instances.push(this);
  }

  observe(target: Element) {
    this.targets.push(target);
  }

  unobserve(target: Element) {
    this.targets = this.targets.filter((item) => item !== target);
  }

  disconnect() {
    this.targets = [];
  }

  takeRecords(): ResizeObserverEntry[] {
    return [];
  }
}

let originalResizeObserver: typeof ResizeObserver;

beforeEach(() => {
  originalResizeObserver = globalThis.ResizeObserver;
  FakeResizeObserver.instances = [];
  globalThis.ResizeObserver = FakeResizeObserver;
});

afterEach(() => {
  cleanup();
  globalThis.ResizeObserver = originalResizeObserver;
  window.history.replaceState(null, "", window.location.href.split("#")[0]);
  window.sessionStorage.clear();
  rs.restoreAllMocks();
});

function resizeTo(width: number) {
  act(() => {
    for (const observer of FakeResizeObserver.instances) {
      if (observer.targets.length === 0) continue;
      observer.callback(
        observer.targets.map(
          (target) =>
            ({ target, contentRect: { width } }) as ResizeObserverEntry,
        ),
        observer,
      );
    }
  });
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

async function openKeys() {
  rs.spyOn(globalThis, "fetch").mockImplementation(async (_, options) => {
    const { action } = JSON.parse(String(options?.body));
    const results: Values = {
      "identity.list": {
        Actor: "owner",
        Workspaces: [{ ID: "w", Name: "Workspace one" }],
        Permissions: { w: ["view", "manage_keys"] },
      },
      "credential.list": [key("daily", "north"), key("nightly", "south")],
    };
    return Response.json({
      resultJson: JSON.stringify(results[action] ?? null),
    });
  });
  rememberSession(window, { ID: "local" });
  window.history.replaceState(null, "", "#!/provider-keys");
  render(<Console />);
  const region = await screen.findByRole("region", {
    name: "Provider keys table",
  });
  return region;
}

/** Moves focus to the next tab stop, as a browser handles the Tab key. */
function pressTab() {
  const focusable = Array.from(
    document.querySelectorAll<HTMLElement>(
      'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])',
    ),
  ).filter((element) => element.tabIndex >= 0);
  const index = focusable.indexOf(document.activeElement as HTMLElement);
  expect(index).toBeGreaterThan(-1);
  const next = focusable[index + 1];
  expect(next).toBeTruthy();
  next.focus();
}

function firstRevoke() {
  const row = screen.getByText("daily").closest("tr")!;
  return within(row).getByRole("button", { name: "Revoke daily" });
}

function focusFirstRevokeByKeyboard() {
  const search = screen.getByRole("searchbox", {
    name: "Filter provider keys",
  });
  search.focus();
  for (let step = 0; step < 5; step++) pressTab();
}

for (const fromWidth of [390, 400]) {
  test(`narrowing the Provider keys table viewport from ${fromWidth}px to 320px keeps the focused action in view`, async () => {
    const region = await openKeys();
    await waitFor(() =>
      expect(
        FakeResizeObserver.instances.some((observer) =>
          observer.targets.includes(region),
        ),
      ).toBe(true),
    );
    const tracking = trackScroll();
    try {
      resizeTo(fromWidth);
      focusFirstRevokeByKeyboard();
      const revoke = firstRevoke();
      expect(document.activeElement).toBe(revoke);
      expect(tracking.scrolled).toEqual([]);

      resizeTo(320);

      expect(document.activeElement).toBe(revoke);
      expect(tracking.scrolled).toContainEqual({
        target: revoke,
        options: { block: "nearest", inline: "nearest" },
      });
    } finally {
      tracking.restore();
    }
  });
}

test("the same keyboard sequence on a fresh 320px load reaches the first Revoke button", async () => {
  await openKeys();
  const tracking = trackScroll();
  try {
    resizeTo(320);
    focusFirstRevokeByKeyboard();
    expect(document.activeElement).toBe(firstRevoke());
    expect(tracking.scrolled).toEqual([]);
  } finally {
    tracking.restore();
  }
});
