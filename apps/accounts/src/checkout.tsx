// SPDX-License-Identifier: Apache-2.0
import { createContext, type ReactNode, useContext } from "react";

/**
 * Opens the Paddle checkout page that accounts-api created. Payment
 * details go only into that page; the app never sees them.
 */
export interface Checkout {
  /**
   * Leaves the app for the checkout page at `url`. The checkout returns the user to
   * the billing account page after the payment and from its back button.
   * `locale` is the selected app language. A synchronous failure throws.
   *
   * Returns a promise that resolves when the browser cancels or fails the
   * navigation and this page stays visible. The promise stays pending while
   * the navigation is in progress and when the browser leaves the page.
   */
  open(url: string, locale: string): Promise<void>;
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
  open(url, locale) {
    const target = checkoutPage(url, locale);
    const navigation: Navigation | undefined = window.navigation;
    if (navigation === undefined) {
      // Without the Navigation API, only a return to the page restores the
      // action; a canceled navigation leaves this promise pending.
      window.location.assign(target);
      return new Promise<void>(() => {});
    }
    let resolveCanceled!: () => void;
    const canceled = new Promise<void>((resolve) => {
      resolveCanceled = resolve;
    });
    const stopListening = () => {
      navigation.removeEventListener("navigateerror", onNavigationError);
      window.removeEventListener("pagehide", onPageHide);
    };
    const onNavigationError = () => {
      stopListening();
      resolveCanceled();
    };
    const onPageHide = () => {
      stopListening();
    };
    navigation.addEventListener("navigateerror", onNavigationError);
    window.addEventListener("pagehide", onPageHide);
    try {
      window.location.assign(target);
    } catch (error) {
      stopListening();
      throw error;
    }
    return canceled;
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
