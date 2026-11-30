// SPDX-License-Identifier: Apache-2.0
import { createContext, type ReactNode, useContext } from "react";
import type { Paddle } from "@paddle/paddle-js";
import type { PaddleSettings } from "./config.ts";

/**
 * Opens the Paddle checkout for a transaction that accounts-api created.
 * Payment details go only into the Paddle checkout; the app never sees them.
 */
export interface Checkout {
  /**
   * Opens the checkout overlay for `transactionId` (`txn_...`) and calls
   * `onClosed` when the user closes it or the payment completes. Rejects
   * when Paddle.js cannot load.
   *
   * When `signal` aborts before the checkout opens, including while Paddle.js
   * still loads, the call resolves without installing the event callback or
   * opening the overlay. The shared Paddle.js load is not canceled, so a later
   * call reuses it.
   *
   * `locale` is the selected app language. Paddle accepts every registered
   * language tag of the app as its checkout `locale`; without it, Paddle uses
   * the browser language.
   */
  open(
    transactionId: string,
    onClosed: () => void,
    signal?: AbortSignal,
    locale?: string,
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
  // at initialization, so the callback of the open checkout lives here.
  let onEvent: ((name: string) => void) | undefined;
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
      eventCallback: (event) => {
        if (event.name !== undefined) onEvent?.(event.name);
      },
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
      // The checkout can lose its permission or view while Paddle.js loads.
      if (signal?.aborted) return;
      onEvent = (name) => {
        if (name === "checkout.closed" || name === "checkout.completed") {
          onClosed();
        }
      };
      paddle.Checkout.open(
        locale === undefined
          ? { transactionId }
          : { transactionId, settings: { locale } },
      );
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
