// SPDX-License-Identifier: Apache-2.0
import { Badge } from "delino-ui/badge";
import { useAuth } from "../auth.tsx";
import { Page } from "../components/shell.tsx";
import { SignInButton, SignInFailureNotice } from "../components/ui.tsx";
import { useI18n } from "../i18n.ts";
import { Link, RouteId, routePath } from "../router.tsx";

/** Route `home`: introduces the account and billing sections. */
export function HomePage({ configured }: { configured: boolean }) {
  const auth = useAuth();
  const { t } = useI18n();
  return (
    <Page narrow>
      <header className="page-header">
        <div>
          <h1>Delino Accounts</h1>
          <p className="muted">{t("home.description")}</p>
        </div>
      </header>
      {configured && !auth.isAuthenticated && !auth.storageUnavailable ? (
        <>
          <SignInButton />
          <SignInFailureNotice />
        </>
      ) : null}
      <ul className="home-sections" role="list">
        <li className="section">
          <h2>{t("home.account.title")}</h2>
          <p className="muted">{t("home.account.description")}</p>
          <Badge>{t("home.account.comingSoon")}</Badge>
        </li>
        <li className="section">
          <h2>{t("home.billing.title")}</h2>
          <p className="muted">{t("home.billing.description")}</p>
          <Link to={routePath({ id: RouteId.Billing })}>
            {t("home.billing.manage")}
          </Link>
        </li>
      </ul>
    </Page>
  );
}
