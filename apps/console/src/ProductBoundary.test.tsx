// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
} from "@testing-library/react";
import { AppShellSkeleton } from "delino-ui/app-shell";
import { lazy, Suspense } from "react";
import messages from "../i18n/messages/en.json";
import { I18nProvider } from "./i18n.ts";
import { ProductBoundary } from "./ProductBoundary.tsx";

afterEach(() => {
  cleanup();
  rs.restoreAllMocks();
});

test("keeps the navigation and offers a retry when a product download fails", async () => {
  const log = rs.spyOn(console, "error").mockImplementation(() => {});
  const reload = rs
    .spyOn(window.location, "reload")
    .mockImplementation(() => {});
  const Product = lazy(() => {
    const error = new Error("Loading chunk product failed.");
    error.name = "ChunkLoadError";
    return Promise.reject(error);
  });

  // An async act returns after React handled the rejected import, so no query
  // has a time limit. In development React builds the component stack of the
  // error, and the first stack reads the source map of the test bundle. On a
  // busy runner that takes longer than 1 s, the default limit of `findByRole`.
  await act(async () => {
    render(
      <I18nProvider initial={{ lang: "en", messages }}>
        <nav aria-label="Console">navigation</nav>
        <ProductBoundary product="sandflow">
          <Suspense fallback={null}>
            <Product />
          </Suspense>
        </ProductBoundary>
      </I18nProvider>,
    );
  });

  expect(screen.getByRole("alert").textContent).toContain(messages.failed);
  expect(screen.getByRole("navigation", { name: "Console" })).toBeTruthy();
  expect(log).toHaveBeenCalledWith("product_view_failed", {
    product: "sandflow",
    errorName: "ChunkLoadError",
  });
  fireEvent.click(screen.getByRole("button", { name: messages.retry }));
  expect(reload).toHaveBeenCalledTimes(1);
});

test("renders AppShellSkeleton while a lazy product bundle is pending", () => {
  const PendingProduct = lazy(() => new Promise<never>(() => {}));
  const { container } = render(
    <I18nProvider initial={{ lang: "en", messages }}>
      <ProductBoundary product="sandflow">
        <Suspense fallback={<AppShellSkeleton label={messages.loading} />}>
          <PendingProduct />
        </Suspense>
      </ProductBoundary>
    </I18nProvider>,
  );

  const status = screen.getByRole("status", { name: messages.loading });
  expect(status.getAttribute("aria-busy")).toBe("true");
  expect(container.querySelector(".dui-shell-skeleton-sidebar")).not.toBeNull();
  expect(container.querySelector(".dui-shell-skeleton-main")).not.toBeNull();
});
