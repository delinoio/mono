// SPDX-License-Identifier: Apache-2.0
import { Banner, BannerVariant } from "delino-ui/banner";
import { Button } from "delino-ui/button";
import { Component, type ReactNode } from "react";
import type { ProductPath } from "./catalog.ts";
import { useI18n } from "./i18n.ts";

function ProductFailure() {
  const { t } = useI18n();
  return (
    <main className="console-product-denied">
      <Banner
        variant={BannerVariant.Danger}
        role="alert"
        actions={
          // A new document is necessary: React.lazy keeps the rejected
          // import, and a new deployment can remove the old product files.
          <Button onClick={() => window.location.reload()}>{t("retry")}</Button>
        }
      >
        {t("failed")}
      </Banner>
    </main>
  );
}

/**
 * Keeps a product that cannot load or render inside the content area, so that
 * the Console top bar and its navigation stay usable.
 */
export class ProductBoundary extends Component<
  { product: ProductPath; children: ReactNode },
  { failed: boolean }
> {
  state = { failed: false };

  static getDerivedStateFromError() {
    return { failed: true };
  }

  componentDidCatch(error: unknown) {
    // The message can contain user content, so record the error name only.
    console.error("product_view_failed", {
      product: this.props.product,
      errorName: error instanceof Error ? error.name : typeof error,
    });
  }

  render() {
    return this.state.failed ? <ProductFailure /> : this.props.children;
  }
}
