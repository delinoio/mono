// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, test } from "@rstest/core";
import { PaddleEnvironment } from "./config.ts";
import { createPaddleCheckout } from "./paddle.tsx";

// These tests drive the real `@paddle/paddle-js` module and the real script
// injection: no SDK mock. happy-dom reports every script with a `src` as a
// failed load by itself because JavaScript file loading is disabled, which
// would race with the events of the test. So `document.head.appendChild`
// records the script element instead of connecting it, and the test controls
// the `load` and `error` events and the `PaddleBillingV1` global that the
// Paddle.js script defines.

const SCRIPT_URL = "https://cdn.paddle.com/paddle/v2/paddle.js";

const paddle = {
  environments: [] as string[],
  options: [] as Record<string, unknown>[],
  opened: [] as unknown[],
};

/** Script elements that the checkout inserted, in order. */
let inserted: HTMLScriptElement[] = [];
/** Script elements that the checkout removed again. */
let removed: Set<Element> = new Set();

const originalAppendChild = document.head.appendChild;
const originalRemove = HTMLScriptElement.prototype.remove;

function installPaddleGlobal() {
  (window as unknown as Record<string, unknown>).PaddleBillingV1 = {
    Environment: { set: (name: string) => paddle.environments.push(name) },
    Initialize: (options: Record<string, unknown>) => {
      paddle.options.push(options);
    },
    Checkout: {
      open(input: { transactionId: string }) {
        paddle.opened.push(input);
        const callback = paddle.options.at(-1)?.eventCallback as
          | ((event: {
              name: string;
              data: { transaction_id: string };
            }) => void)
          | undefined;
        callback?.({
          name: "checkout.loaded",
          data: { transaction_id: input.transactionId },
        });
      },
    },
  };
}

/** Waits until the checkout inserts its next script element, and returns it. */
async function insertedScript(previous: number) {
  for (let i = 0; i < 50 && inserted.length <= previous; i++) {
    await new Promise((resolve) => setTimeout(resolve, 0));
  }
  expect(inserted).toHaveLength(previous + 1);
  const script = inserted[previous]!;
  expect(script.src).toBe(SCRIPT_URL);
  return script;
}

function newCheckout() {
  return createPaddleCheckout({
    clientToken: "test_token",
    environment: PaddleEnvironment.Sandbox,
  });
}

beforeEach(() => {
  paddle.environments.length = 0;
  paddle.options.length = 0;
  paddle.opened.length = 0;
  inserted = [];
  removed = new Set();
  delete (window as unknown as Record<string, unknown>).PaddleBillingV1;
  document.head.appendChild = function <T extends Node>(node: T): T {
    if (node instanceof HTMLScriptElement) inserted.push(node);
    return node;
  };
  HTMLScriptElement.prototype.remove = function (this: HTMLScriptElement) {
    removed.add(this);
  };
});

afterEach(() => {
  document.head.appendChild = originalAppendChild;
  HTMLScriptElement.prototype.remove = originalRemove;
  delete (window as unknown as Record<string, unknown>).PaddleBillingV1;
});

describe("createPaddleCheckout", () => {
  test("loads Paddle.js once with the configured token and opens the transaction", async () => {
    const checkout = newCheckout();
    let closed = 0;
    const first = checkout.open("txn_1", () => closed++);
    const script = await insertedScript(0);
    installPaddleGlobal();
    script.dispatchEvent(new Event("load"));
    await first;
    await checkout.open("txn_2", () => closed++);
    expect(inserted).toHaveLength(1);
    expect(paddle.environments).toEqual(["sandbox"]);
    expect(paddle.options).toHaveLength(1);
    expect(paddle.options[0]).toEqual(
      expect.objectContaining({ token: "test_token" }),
    );
    expect(paddle.opened).toEqual([
      { transactionId: "txn_1" },
      { transactionId: "txn_2" },
    ]);
    const callback = paddle.options[0]!.eventCallback as (event: {
      name?: string;
    }) => void;
    callback({ name: "checkout.loaded" });
    expect(closed).toBe(0);
    callback({ name: "checkout.closed" });
    callback({ name: "checkout.completed" });
    expect(closed).toBe(2);
  });

  test("loads the script again after a script error and opens the transaction", async () => {
    const checkout = newCheckout();
    const failed = checkout.open("txn_1", () => {});
    const failedAssertion = expect(failed).rejects.toThrow(
      "Failed to load Paddle.js",
    );
    const firstScript = await insertedScript(0);
    firstScript.dispatchEvent(new Event("error"));
    await failedAssertion;
    // The failed element is removed, so the retry cannot reuse it.
    expect(removed.has(firstScript)).toBe(true);
    expect(paddle.options).toHaveLength(0);

    const retry = checkout.open("txn_1", () => {});
    const secondScript = await insertedScript(1);
    expect(secondScript).not.toBe(firstScript);
    installPaddleGlobal();
    secondScript.dispatchEvent(new Event("load"));
    await retry;
    expect(paddle.opened).toEqual([{ transactionId: "txn_1" }]);
    expect(paddle.options).toHaveLength(1);

    // A third attempt reuses the initialization: no script, no Initialize.
    await checkout.open("txn_2", () => {});
    expect(inserted).toHaveLength(2);
    expect(paddle.options).toHaveLength(1);
    expect(paddle.opened).toEqual([
      { transactionId: "txn_1" },
      { transactionId: "txn_2" },
    ]);
  });

  test("opens the checkout in the selected app language", async () => {
    const checkout = newCheckout();
    const opening = checkout.open("txn_1", () => {}, undefined, "pt-BR");
    const script = await insertedScript(0);
    installPaddleGlobal();
    script.dispatchEvent(new Event("load"));
    await opening;
    expect(paddle.opened).toEqual([
      { transactionId: "txn_1", settings: { locale: "pt-BR" } },
    ]);
  });

  test("reads the locale function when the SDK opens the overlay", async () => {
    const checkout = newCheckout();
    let language = "en";
    const opening = checkout.open(
      "txn_1",
      () => {},
      undefined,
      () => language,
    );
    const script = await insertedScript(0);
    // The user switches the language while Paddle.js still loads.
    language = "ko";
    installPaddleGlobal();
    script.dispatchEvent(new Event("load"));
    await opening;
    expect(paddle.opened).toEqual([
      { transactionId: "txn_1", settings: { locale: "ko" } },
    ]);
  });

  test("omits the locale when the locale function returns undefined", async () => {
    const checkout = newCheckout();
    const opening = checkout.open(
      "txn_1",
      () => {},
      undefined,
      () => undefined,
    );
    const script = await insertedScript(0);
    installPaddleGlobal();
    script.dispatchEvent(new Event("load"));
    await opening;
    expect(paddle.opened).toEqual([{ transactionId: "txn_1" }]);
  });

  test("fails and retries the load when the script defines no Paddle global", async () => {
    const checkout = newCheckout();
    for (const previous of [0, 1]) {
      const failed = checkout.open("txn_1", () => {});
      const failedAssertion = expect(failed).rejects.toThrow(
        "Paddle checkout could not load",
      );
      const script = await insertedScript(previous);
      script.dispatchEvent(new Event("load"));
      await failedAssertion;
      expect(removed.has(script)).toBe(true);
    }
    expect(paddle.options).toHaveLength(0);

    const retry = checkout.open("txn_1", () => {});
    const retryScript = await insertedScript(2);
    expect(removed.has(retryScript)).toBe(false);
    installPaddleGlobal();
    retryScript.dispatchEvent(new Event("load"));
    await retry;
    await checkout.open("txn_2", () => {});
    expect(inserted).toHaveLength(3);
    expect(removed).toEqual(new Set(inserted.slice(0, 2)));
    expect(paddle.options).toHaveLength(1);
    expect(paddle.opened).toEqual([
      { transactionId: "txn_1" },
      { transactionId: "txn_2" },
    ]);
  });

  test("uses the preinstalled Paddle global without inserting a script", async () => {
    installPaddleGlobal();
    const checkout = newCheckout();
    await checkout.open("txn_1", () => {});
    expect(inserted).toHaveLength(0);
    expect(removed.size).toBe(0);
    expect(paddle.options).toHaveLength(1);
    expect(paddle.opened).toEqual([{ transactionId: "txn_1" }]);
  });

  test("shares one script load between concurrent attempts", async () => {
    const checkout = newCheckout();
    const a = checkout.open("txn_1", () => {});
    const b = checkout.open("txn_2", () => {});
    const script = await insertedScript(0);
    installPaddleGlobal();
    script.dispatchEvent(new Event("load"));
    await Promise.all([a, b]);
    expect(inserted).toHaveLength(1);
    expect(paddle.options).toHaveLength(1);
  });

  describe("routes terminal events by transaction", () => {
    type Event = { name: string; data?: { transaction_id: string } };
    function eventCallback() {
      return paddle.options[0]!.eventCallback as (event: Event) => void;
    }
    function send(name: string, transactionId?: string) {
      eventCallback()({
        name,
        data:
          transactionId === undefined
            ? undefined
            : { transaction_id: transactionId },
      });
    }
    async function openTwo() {
      installPaddleGlobal();
      const checkout = newCheckout();
      const closed = { a: 0, b: 0 };
      await checkout.open("txn_a", () => closed.a++);
      await checkout.open("txn_b", () => closed.b++);
      expect(paddle.opened).toEqual([
        { transactionId: "txn_a" },
        { transactionId: "txn_b" },
      ]);
      return { checkout, closed };
    }

    for (const terminal of ["checkout.closed", "checkout.completed"]) {
      test(`calls only the callback of A for a late ${terminal} after B opened`, async () => {
        const { closed } = await openTwo();
        send(terminal, "txn_a");
        expect(closed).toEqual({ a: 1, b: 0 });
        send(terminal, "txn_b");
        expect(closed).toEqual({ a: 1, b: 1 });
      });

      test(`calls only the callback of B for ${terminal} of B before A`, async () => {
        const { closed } = await openTwo();
        send(terminal, "txn_b");
        expect(closed).toEqual({ a: 0, b: 1 });
        send(terminal, "txn_a");
        expect(closed).toEqual({ a: 1, b: 1 });
      });
    }

    test("removes the entry on the terminal event", async () => {
      const { closed } = await openTwo();
      send("checkout.completed", "txn_a");
      // A later close of the same transaction finds no callback.
      send("checkout.closed", "txn_a");
      expect(closed).toEqual({ a: 1, b: 0 });
      // An event for a transaction that never opened calls nothing.
      send("checkout.closed", "txn_unknown");
      expect(closed).toEqual({ a: 1, b: 0 });
    });

    test("keeps the callback through loaded events and warnings", async () => {
      const { closed } = await openTwo();
      send("checkout.loaded", "txn_a");
      send("checkout.error", "txn_a");
      send("checkout.warning", "txn_a");
      expect(closed).toEqual({ a: 0, b: 0 });
      send("checkout.closed", "txn_a");
      expect(closed).toEqual({ a: 1, b: 0 });
    });

    test("routes an unscoped terminal event to the checkout that opened last", async () => {
      const { closed } = await openTwo();
      send("checkout.closed");
      expect(closed).toEqual({ a: 0, b: 1 });
    });

    test("replaces the callback when the same transaction opens again", async () => {
      installPaddleGlobal();
      const checkout = newCheckout();
      let first = 0;
      let second = 0;
      await checkout.open("txn_a", () => first++);
      await checkout.open("txn_a", () => second++);
      send("checkout.closed", "txn_a");
      expect([first, second]).toEqual([0, 1]);
    });

    test("settles the opening wait when a terminal event ends the launch", async () => {
      // The SDK reports a close without a load, and the launch resolves.
      installPaddleGlobal();
      const open = (window as unknown as Record<string, any>).PaddleBillingV1
        .Checkout;
      open.open = (input: { transactionId: string }) => {
        paddle.opened.push(input);
        queueMicrotask(() => send("checkout.closed", input.transactionId));
      };
      const checkout = newCheckout();
      let closed = 0;
      await checkout.open("txn_a", () => closed++);
      expect(closed).toBe(1);
    });

    describe("opening errors", () => {
      function installSilentGlobal() {
        installPaddleGlobal();
        const open = (window as unknown as Record<string, any>).PaddleBillingV1
          .Checkout;
        open.open = (input: { transactionId: string }) => {
          paddle.opened.push(input);
        };
      }

      test("rejects the launch on an unscoped fatal error and drops its callback", async () => {
        installSilentGlobal();
        const checkout = newCheckout();
        let closed = 0;
        const opening = checkout.open("txn_a", () => closed++);
        const assertion = expect(opening).rejects.toThrow(
          "Paddle checkout could not open",
        );
        await new Promise((resolve) => setTimeout(resolve, 0));
        send("checkout.error");
        await assertion;
        send("checkout.closed", "txn_a");
        expect(closed).toBe(0);
      });

      test("keeps a loaded checkout of A when B fails to open", async () => {
        installPaddleGlobal();
        const checkout = newCheckout();
        let closedA = 0;
        let closedB = 0;
        await checkout.open("txn_a", () => closedA++);
        const sdk = (window as unknown as Record<string, any>).PaddleBillingV1
          .Checkout;
        sdk.open = (input: { transactionId: string }) => {
          paddle.opened.push(input);
        };
        const opening = checkout.open("txn_b", () => closedB++);
        const assertion = expect(opening).rejects.toThrow(
          "Paddle checkout could not open",
        );
        await new Promise((resolve) => setTimeout(resolve, 0));
        send("checkout.error");
        await assertion;
        send("checkout.closed", "txn_b");
        send("checkout.closed", "txn_a");
        expect([closedA, closedB]).toEqual([1, 0]);
      });

      test("ignores a fatal error of another transaction while B opens", async () => {
        installSilentGlobal();
        const checkout = newCheckout();
        let closed = 0;
        const opening = checkout.open("txn_b", () => closed++);
        await new Promise((resolve) => setTimeout(resolve, 0));
        send("checkout.error", "txn_other");
        send("checkout.loaded", "txn_b");
        await opening;
        send("checkout.completed", "txn_b");
        expect(closed).toBe(1);
      });

      test("rejects and drops the callback when the SDK throws", async () => {
        installPaddleGlobal();
        (
          window as unknown as Record<string, any>
        ).PaddleBillingV1.Checkout.open = () => {
          throw new Error("open failed");
        };
        const checkout = newCheckout();
        let closed = 0;
        await expect(checkout.open("txn_a", () => closed++)).rejects.toThrow(
          "open failed",
        );
        send("checkout.closed", "txn_a");
        expect(closed).toBe(0);
      });
    });

    test("never registers the callback of an aborted queued launch", async () => {
      installPaddleGlobal();
      const checkout = newCheckout();
      let closedA = 0;
      let closedB = 0;
      await checkout.open("txn_a", () => closedA++);
      const controller = new AbortController();
      controller.abort();
      await checkout.open("txn_b", () => closedB++, controller.signal);
      expect(paddle.opened).toEqual([{ transactionId: "txn_a" }]);
      send("checkout.closed", "txn_b");
      expect([closedA, closedB]).toEqual([0, 0]);
      send("checkout.closed", "txn_a");
      expect([closedA, closedB]).toEqual([1, 0]);
    });

    test("never launches a queued checkout that is aborted while an earlier launch waits to open", async () => {
      installPaddleGlobal();
      // Hold the `checkout.loaded` event of A, so that its launch stays
      // pending and B has to wait in the queue behind it.
      (window as unknown as Record<string, any>).PaddleBillingV1.Checkout.open =
        (input: { transactionId: string }) => {
          paddle.opened.push(input);
        };
      const checkout = newCheckout();
      let closedA = 0;
      let closedB = 0;
      const openingA = checkout.open("txn_a", () => closedA++);
      for (let i = 0; i < 50 && paddle.opened.length === 0; i++) {
        await new Promise((resolve) => setTimeout(resolve, 0));
      }
      // A entered the SDK and still waits for its `checkout.loaded` event.
      expect(paddle.opened).toEqual([{ transactionId: "txn_a" }]);
      const controller = new AbortController();
      const openingB = checkout.open(
        "txn_b",
        () => closedB++,
        controller.signal,
      );
      // Let B pass the first abort check and reach the queue behind A.
      await new Promise((resolve) => setTimeout(resolve, 0));
      controller.abort();
      send("checkout.loaded", "txn_a");
      await Promise.all([openingA, openingB]);
      expect(paddle.opened).toEqual([{ transactionId: "txn_a" }]);
      send("checkout.closed", "txn_b");
      expect([closedA, closedB]).toEqual([0, 0]);
      send("checkout.closed", "txn_a");
      expect([closedA, closedB]).toEqual([1, 0]);
    });
  });

  describe("when the caller aborts", () => {
    function eventCallback() {
      return paddle.options[0]!.eventCallback as (event: {
        name?: string;
      }) => void;
    }

    test("opens nothing and installs no callback when the signal aborts while Paddle.js loads", async () => {
      const checkout = newCheckout();
      const controller = new AbortController();
      let staleClosed = 0;
      const stale = checkout.open(
        "txn_stale",
        () => staleClosed++,
        controller.signal,
      );
      const script = await insertedScript(0);
      controller.abort();
      installPaddleGlobal();
      script.dispatchEvent(new Event("load"));
      await stale;
      expect(paddle.opened).toEqual([]);
      // The shared load finished and initialized Paddle.js once.
      expect(paddle.options).toHaveLength(1);
      eventCallback()({ name: "checkout.closed" });
      expect(staleClosed).toBe(0);

      // A later valid attempt reuses the loader and opens its transaction.
      let closed = 0;
      await checkout.open("txn_current", () => closed++);
      expect(inserted).toHaveLength(1);
      expect(paddle.options).toHaveLength(1);
      expect(paddle.opened).toEqual([{ transactionId: "txn_current" }]);
      eventCallback()({ name: "checkout.closed" });
      expect(closed).toBe(1);
      expect(staleClosed).toBe(0);
    });

    test("does not replace the callback of the open checkout with a stale attempt", async () => {
      const checkout = newCheckout();
      let currentClosed = 0;
      const current = checkout.open("txn_current", () => currentClosed++);
      const controller = new AbortController();
      let staleClosed = 0;
      const stale = checkout.open(
        "txn_stale",
        () => staleClosed++,
        controller.signal,
      );
      const script = await insertedScript(0);
      controller.abort();
      installPaddleGlobal();
      script.dispatchEvent(new Event("load"));
      await Promise.all([current, stale]);
      expect(paddle.opened).toEqual([{ transactionId: "txn_current" }]);
      eventCallback()({ name: "checkout.completed" });
      expect(currentClosed).toBe(1);
      expect(staleClosed).toBe(0);
    });

    test("keeps the loader available after a stale attempt whose load failed", async () => {
      const checkout = newCheckout();
      const controller = new AbortController();
      const stale = checkout.open("txn_stale", () => {}, controller.signal);
      const staleAssertion = expect(stale).rejects.toThrow(
        "Failed to load Paddle.js",
      );
      const first = await insertedScript(0);
      controller.abort();
      first.dispatchEvent(new Event("error"));
      await staleAssertion;

      const retry = checkout.open("txn_current", () => {});
      const second = await insertedScript(1);
      installPaddleGlobal();
      second.dispatchEvent(new Event("load"));
      await retry;
      expect(paddle.opened).toEqual([{ transactionId: "txn_current" }]);
    });
  });
});
