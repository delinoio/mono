// SPDX-License-Identifier: Apache-2.0
import { createContext, type ReactNode, useContext } from "react";
import type { Paddle, PaddleEventData } from "@paddle/paddle-js";
import type { PaddleSettings } from "./config.ts";

/**
 * Opens the Paddle checkout for a transaction that accounts-api created.
 * Payment details go only into the Paddle checkout; the app never sees them.
 */
export interface Checkout {
  /**
   * Opens the checkout overlay for `transactionId` (`txn_...`) and calls
   * `onClosed` when the user closes it or the payment completes. Resolves when
   * Paddle reports that the checkout loaded, closed, or completed. Rejects
   * when Paddle.js cannot load or reports a fatal opening error.
   *
   * An aborted signal prevents a queued call from opening the overlay. If the
   * SDK call has already started, its launch still settles before the next
   * one starts. The caller uses the signal to ignore errors from a stale view.
   * The shared Paddle.js load is not canceled.
   *
   * `locale` is the selected app language. Paddle accepts every registered
   * language tag of the app as its checkout `locale`; without it, Paddle uses
   * the browser language. A function is called right before the SDK opens the
   * overlay, after Paddle.js has loaded and any queued launch has settled, so
   * a language switch during those waits still reaches the overlay.
   */
  open(
    transactionId: string,
    onClosed: () => void,
    signal?: AbortSignal,
    locale?: string | (() => string | undefined),
  ): Promise<void>;
}

/** The Paddle.js v2 (Paddle Billing) script that defines `PaddleBillingV1`. */
const PADDLE_SCRIPT_URL = "https://cdn.paddle.com/paddle/v2/paddle.js";

/**
 * Loads Paddle.js and returns its global. Removes the script if the request
 * fails or if the script loads without the global.
 *
 * Workaround: `initializePaddle` of `@paddle/paddle-js` 1.6.6 keeps the
 * promise of its script load in a private module-level map and never clears
 * it, so one `error` event of the script makes every later `initializePaddle`
 * call reject without a new request, and the failed `<script>` element stays
 * in the document. This helper owns the script load instead: a failed attempt
 * removes its element and rejects without caching anything, so the next
 * attempt requests the script again. Scope: this file only; the SDK still
 * provides the types and `getPaddleInstance`. Remove this helper and use
 * `initializePaddle` again when a `@paddle/paddle-js` release clears the
 * cached promise after a failed script load.
 */
function loadPaddleScript(
  getPaddle: () => Paddle | undefined,
): Promise<Paddle> {
  return new Promise((resolve, reject) => {
    const script = document.createElement("script");
    script.src = PADDLE_SCRIPT_URL;
    function fail(error: Error) {
      script.remove();
      reject(error);
    }
    script.addEventListener("load", () => {
      const paddle = getPaddle();
      if (paddle === undefined) {
        fail(new Error("Paddle checkout could not load"));
        return;
      }
      resolve(paddle);
    });
    script.addEventListener("error", () =>
      fail(new Error("Failed to load Paddle.js")),
    );
    const parent = document.head ?? document.body;
    if (parent === null || parent === undefined) {
      reject(new Error("Cannot inject Paddle.js without a head or body"));
      return;
    }
    parent.appendChild(script);
  });
}

/** Creates the checkout that loads Paddle.js on first use. */
export function createPaddleCheckout(settings: PaddleSettings): Checkout {
  // Paddle.js reports checkout events through the one callback that it gets
  // at initialization, so the checkout routes them from here.
  //
  // Terminal callbacks live by transaction ID until Paddle reports that the
  // checkout closed or completed. A later launch must not replace them: Paddle
  // sends `checkout.loaded` before the terminal event, and the user can start
  // the next transaction in between.
  const terminalCallbacks = new Map<string, () => void>();
  // The launch that still waits for Paddle to open its checkout. Launches are
  // serialized through `opening`, so at most one launch waits at a time.
  let launching:
    | {
        transactionId: string;
        resolve: () => void;
        reject: (error: Error) => void;
      }
    | undefined;
  function handleEvent({ name, data }: PaddleEventData) {
    const eventTransactionId = data?.transaction_id;
    const waiting =
      launching !== undefined &&
      (eventTransactionId === undefined ||
        eventTransactionId === launching.transactionId)
        ? launching
        : undefined;
    if (name === "checkout.error") {
      // Fatal errors carry no transaction ID. They only fail a launch that
      // still waits to open; an error after the load is not terminal.
      if (waiting !== undefined) {
        launching = undefined;
        terminalCallbacks.delete(waiting.transactionId);
        waiting.reject(new Error("Paddle checkout could not open"));
      }
      return;
    }
    if (
      name !== "checkout.loaded" &&
      name !== "checkout.closed" &&
      name !== "checkout.completed"
    ) {
      return;
    }
    if (waiting !== undefined) {
      launching = undefined;
      waiting.resolve();
    }
    if (name === "checkout.loaded") return;
    // Without a transaction ID, route the terminal event to the checkout that
    // opened last, as before the callbacks were keyed.
    const target =
      eventTransactionId ?? Array.from(terminalCallbacks.keys()).at(-1);
    if (target === undefined) return;
    const onClosed = terminalCallbacks.get(target);
    if (onClosed === undefined) return;
    terminalCallbacks.delete(target);
    onClosed();
  }
  // Fatal errors have no checkout or transaction ID. Let Paddle settle each
  // launch before calling open again, even when the initiating view is gone.
  let opening = Promise.resolve();
  // The initialized Paddle.js. A failed load clears it, so only a successful
  // initialization is reused and the script is requested once.
  let loading: Promise<Paddle> | undefined;
  async function load(): Promise<Paddle> {
    const { getPaddleInstance } = await import("@paddle/paddle-js");
    const getPaddle = () => getPaddleInstance("v1");
    const paddle = getPaddle() ?? (await loadPaddleScript(getPaddle));
    paddle.Environment.set(settings.environment);
    paddle.Initialize({
      token: settings.clientToken,
      eventCallback: handleEvent,
    });
    return paddle;
  }
  return {
    async open(transactionId, onClosed, signal, locale) {
      loading ??= load();
      const attempt = loading;
      let paddle: Paddle;
      try {
        paddle = await attempt;
      } catch (error) {
        if (loading === attempt) loading = undefined;
        throw error;
      }
      if (signal?.aborted) return;
      const launch = opening.then(() => {
        if (signal?.aborted) return;
        return new Promise<void>((resolve, reject) => {
          // Reopening a transaction replaces its earlier callback.
          terminalCallbacks.delete(transactionId);
          terminalCallbacks.set(transactionId, onClosed);
          launching = { transactionId, resolve, reject };
          try {
            const openLocale = typeof locale === "function" ? locale() : locale;
            paddle.Checkout.open(
              openLocale === undefined
                ? { transactionId }
                : { transactionId, settings: { locale: openLocale } },
            );
          } catch (error) {
            launching = undefined;
            terminalCallbacks.delete(transactionId);
            reject(error);
          }
        });
      });
      // Keep a failed launch from rejecting the next queued attempt.
      opening = launch.catch(() => {});
      await launch;
    },
  };
}

const CheckoutContext = createContext<Checkout | undefined>(undefined);

export function CheckoutProvider({
  checkout,
  children,
}: {
  checkout: Checkout | undefined;
  children: ReactNode;
}) {
  return (
    <CheckoutContext.Provider value={checkout}>
      {children}
    </CheckoutContext.Provider>
  );
}

/** The checkout, or undefined when this build has no Paddle configuration. */
export function useCheckout(): Checkout | undefined {
  return useContext(CheckoutContext);
}
