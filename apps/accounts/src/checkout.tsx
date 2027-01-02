// SPDX-License-Identifier: Apache-2.0
import { createContext, type ReactNode, useContext } from "react";

export interface CheckoutNavigation {
  returned: Promise<void>;
  stop(): void;
}

/**
 * Opens the Paddle checkout page that accounts-api created. Payment
 * details go only into that page; the app never sees them.
 */
export interface Checkout {
  /**
   * Leaves the app for the checkout page at `url`. The checkout returns the user to
   * the billing account page after the payment and from its back button.
   * `locale` is the selected app language. A hosted launch stays pending
   * until the browser returns, cancels navigation or the view ends.
   */
  open(
    url: string,
    locale: string,
    signal: AbortSignal,
  ): void | CheckoutNavigation;
}

/**
 * The address of the checkout page in the app language. Throws for an address that is not
 * HTTPS, without the address in the message, because it lets everyone pay.
 */
export function checkoutPage(url: string, locale: string): string {
  const invalidAddress = "The checkout address is not valid";
  let page: URL;
  try {
    page = new URL(url);
  } catch {
    throw new Error(invalidAddress);
  }
  if (page.protocol !== "https:") {
    throw new Error(invalidAddress);
  }
  page.searchParams.set("locale", locale);
  return page.href;
}

export const hostedCheckout: Checkout = {
  open(url, locale, signal) {
    const page = checkoutPage(url, locale);
    const listeners = new AbortController();
    const options = { signal: listeners.signal };
    const finish = () => listeners.abort();
    const returned = new Promise<void>((resolve) => {
      listeners.signal.addEventListener("abort", () => resolve(), {
        once: true,
      });
    });
    // A new account or payment scope can launch again immediately. Stop
    // the outstanding document load before relinquishing this scope.
    const stop = () => {
      if (listeners.signal.aborted) return;
      window.stop();
      finish();
    };
    signal.addEventListener("abort", stop, options);
    window.addEventListener(
      "pageshow",
      (event) => {
        if (event.persisted) finish();
      },
      options,
    );
    const navigation = window.navigation;
    navigation?.addEventListener(
      "navigate",
      (event) => {
        const entry = navigation.currentEntry;
        event.signal.addEventListener(
          "abort",
          () => {
            // pushState and replaceState abort the NavigateEvent before they
            // update the history entry, but the checkout can still load.
            // Wait for the history change before treating this as browser Stop.
            window.setTimeout(() => {
              if (navigation.currentEntry === entry) finish();
            }, 0);
          },
          options,
        );
      },
      { ...options, once: true },
    );
    try {
      window.location.assign(page);
    } catch (error) {
      finish();
      throw error;
    }
    return { returned, stop };
  },
};

/** The billing account whose hosted checkout this browser tab opened last. */
const OPENED_CHECKOUT_KEY = "delino-accounts.opened-checkout";

/**
 * Remembers that this tab leaves for the checkout of an account. The app
 * starts again when Paddle returns the user, so memory cannot keep this.
 * Without session storage, the return behaves like any other first load.
 */
export function rememberOpenedCheckout(billingAccountId: string): void {
  try {
    window.sessionStorage.setItem(OPENED_CHECKOUT_KEY, billingAccountId);
  } catch {
    // The browser denies session storage.
  }
}

/** Whether this tab opened a checkout of the account that is not settled. */
export function hasOpenedCheckout(billingAccountId: string): boolean {
  try {
    return (
      window.sessionStorage.getItem(OPENED_CHECKOUT_KEY) === billingAccountId
    );
  } catch {
    return false;
  }
}

export function forgetOpenedCheckout(): void {
  try {
    window.sessionStorage.removeItem(OPENED_CHECKOUT_KEY);
  } catch {
    // The browser denies session storage.
  }
}

const CheckoutContext = createContext<Checkout>(hostedCheckout);

/** Provides the checkout; tests pass their own. */
export function CheckoutProvider({
  checkout = hostedCheckout,
  children,
}: {
  checkout?: Checkout;
  children: ReactNode;
}) {
  return (
    <CheckoutContext.Provider value={checkout}>
      {children}
    </CheckoutContext.Provider>
  );
}

export function useCheckout(): Checkout {
  return useContext(CheckoutContext);
}
