// SPDX-License-Identifier: Apache-2.0
import { DelinoLogoMark } from "delino-ui/app-shell";
import { Badge, BadgeVariant } from "delino-ui/badge";
import { Banner, BannerVariant } from "delino-ui/banner";
import { Button, ButtonSize, ButtonVariant } from "delino-ui/button";
import { Skeleton } from "delino-ui/skeleton";
import { type MessageKey, useI18n } from "../i18n.ts";
import { hrefOf, navigate } from "../router.tsx";
import { Failure } from "../ui/failure.tsx";
import { useWorkspace } from "../workspace-context.tsx";

export function SignInCard({
  title,
  product,
  intro,
}: {
  title: MessageKey;
  product: string;
  intro: MessageKey;
}) {
  const { t } = useI18n();
  const workspace = useWorkspace();

  return (
    <div className="centered-stage">
      <section className="sign-in-card" aria-labelledby="sign-in-title">
        <div className="card-brand-header">
          <DelinoLogoMark product={product} className="card-brand-logo" />
          <h1
            id="sign-in-title"
            className="card-brand-title"
            tabIndex={-1}
            data-screen-title=""
          >
            {t(title)}
          </h1>
          <Badge variant={BadgeVariant.AccentSubtle}>{product}</Badge>
        </div>
        <p className="card-lead">{t(intro)}</p>
        {workspace.statusError ? (
          <Failure
            error={workspace.statusError}
            retry={workspace.retryStatus}
          />
        ) : workspace.statusLoading || !workspace.status ? (
          <div className="loading-stack" aria-busy="true">
            <span className="sr-only">{t("common.loading")}</span>
            <Skeleton height="44px" />
          </div>
        ) : !workspace.status.configured ? (
          <Banner variant={BannerVariant.Info} role="status">
            {t("signIn.notConfigured")}
          </Banner>
        ) : workspace.signingIn ? (
          <>
            {workspace.deviceCode ? (
              <div className="device-code-panel">
                <p className="muted">{t("auth.verify")}</p>
                <code className="device-code">{workspace.deviceCode}</code>
              </div>
            ) : (
              <div className="loading-stack" aria-busy="true">
                <span className="sr-only">{t("common.loading")}</span>
                <Skeleton height="72px" />
              </div>
            )}
            <Button
              variant={ButtonVariant.Secondary}
              fullWidth
              onClick={() => void workspace.signOut()}
            >
              {t("common.cancel")}
            </Button>
          </>
        ) : (
          <Button
            fullWidth
            size={ButtonSize.Large}
            onClick={() => void workspace.signIn()}
          >
            {t("auth.signIn")}
          </Button>
        )}
        {workspace.isDesktop ? (
          <>
            <div className="card-divider" aria-hidden="true" />
            <Button
              variant={ButtonVariant.Secondary}
              fullWidth
              onClick={() => navigate(hrefOf("sessions", "local"))}
            >
              {t("sessions.openLocalMode")}
            </Button>
          </>
        ) : null}
      </section>
    </div>
  );
}
