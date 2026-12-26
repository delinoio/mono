// SPDX-License-Identifier: Apache-2.0
import { Banner, BannerVariant } from "delino-ui/banner";
import { Button } from "delino-ui/button";
import { PageHeader } from "delino-ui/page-header";
import { Component, type ReactNode } from "react";
import { useI18n } from "../i18n.ts";
import { hrefOf, Link } from "../router.tsx";
import { reportError } from "../telemetry.ts";

/** Keeps the navigation when a screen has a defect. */
export class ErrorBoundary extends Component<
  {
    /** Another route shows its screen again. */
    route: string;
    children: ReactNode;
  },
  { failed: boolean }
> {
  override state = { failed: false };

  static getDerivedStateFromError() {
    return { failed: true };
  }

  override componentDidCatch(error: unknown) {
    reportError(error);
  }

  override componentDidUpdate(previous: { route: string }) {
    if (this.state.failed && previous.route !== this.props.route) {
      this.setState({ failed: false });
    }
  }

  override render() {
    return this.state.failed ? <CrashedScreen /> : this.props.children;
  }
}

function CrashedScreen() {
  const { t } = useI18n();
  return (
    <div className="section-stack">
      <PageHeader title={t("app.crashed")} />
      <Banner
        variant={BannerVariant.Danger}
        role="alert"
        actions={
          <>
            <Button onClick={() => window.location.reload()}>
              {t("app.reload")}
            </Button>
            <Link
              to={hrefOf()}
              className="dui-button"
              data-variant="secondary"
              data-size="medium"
            >
              {t("home.title")}
            </Link>
          </>
        }
      >
        {t("app.crashedText")}
      </Banner>
    </div>
  );
}
