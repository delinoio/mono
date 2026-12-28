// SPDX-License-Identifier: Apache-2.0
import { afterEach, expect, rs, test } from "@rstest/core";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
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

  expect((await screen.findByRole("alert")).textContent).toContain(
    messages.failed,
  );
  expect(screen.getByRole("navigation", { name: "Console" })).toBeTruthy();
  expect(log).toHaveBeenCalledWith("product_view_failed", {
    product: "sandflow",
    errorName: "ChunkLoadError",
  });
  fireEvent.click(screen.getByRole("button", { name: messages.retry }));
  expect(reload).toHaveBeenCalledTimes(1);
});
