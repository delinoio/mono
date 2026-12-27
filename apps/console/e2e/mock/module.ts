// SPDX-License-Identifier: Apache-2.0
import { beforeEach, type Browser } from "@e2e-dev/web";

// Module-level checks exercise states that the shared directory filters out,
// such as a product login, an invitation or a deleted organization.
type Product = NonNullable<Window["moduleFixture"]>;

export function mountModule(browser: Browser, product: Product) {
  return browser.addInitScript((name) => {
    window.moduleFixture = name;
  }, product);
}

export function useModuleFixture(product: Product) {
  beforeEach(async ({ browser }) => {
    await mountModule(browser, product);
  });
}
