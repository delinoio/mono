// SPDX-License-Identifier: Apache-2.0

const CONSOLE_URL = "https://console.delino.io";

/** Account settings live in Delino Accounts. */
export const ACCOUNTS_URL = "https://accounts.delino.io";

/**
 * The OwnSand console, which owns device management (enrollment, device
 * limits including the vCPU overcommit, device removal).
 */
export const OWNSAND_CONSOLE_URL = "https://console.delino.io/products/ownsand";

/** The SandRun product entry point for runner profiles. */
export const SANDRUN_CONSOLE_URL = "https://console.delino.io/products/sandrun";

/** URLs for the Delino Suite app switcher, matching the current environment. */
export function suiteAppUrls(): {
  accounts: string;
  ownsand: string;
  sandrun: string;
  sandcrew: string;
} {
  const host = typeof window !== "undefined" ? window.location.hostname : "";
  if (host.endsWith(".delino.localhost")) {
    return {
      accounts: "https://accounts.delino.localhost/",
      ownsand: "https://console.delino.localhost/products/ownsand",
      sandrun: "https://console.delino.localhost/products/sandrun",
      sandcrew: "https://console.delino.localhost/products/sandcrew",
    };
  }
  return {
    accounts: ACCOUNTS_URL,
    ownsand: OWNSAND_CONSOLE_URL,
    sandrun: SANDRUN_CONSOLE_URL,
    sandcrew: `${CONSOLE_URL}/products/sandcrew`,
  };
}
