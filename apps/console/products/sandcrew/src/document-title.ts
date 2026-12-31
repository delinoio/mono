// SPDX-License-Identifier: Apache-2.0
import {
  pageTitle,
  useDocumentTitle,
} from "../../../src/shared/document-title.tsx";
import { useI18n } from "./i18n.ts";
import { type Route, RouteId } from "./router.tsx";

/** Sets the browser tab title to the active SandCrew page and product. */
export function useSandCrewDocumentTitle(route: Route) {
  const { t } = useI18n();
  const page = (() => {
    switch (route.id) {
      case RouteId.OrganizationPick:
        return t("organizations.title");
      case RouteId.SignInCallback:
        return t("auth.signingIn");
      case RouteId.NotFound:
        return t("notFound.title");
      case RouteId.SessionList:
        return t("nav.sessions");
      case RouteId.SessionNew:
        return t("nav.newSession");
      case RouteId.SessionChat:
        return t("nav.sessions");
      case RouteId.SettingsUser:
        return t("nav.settings");
      case RouteId.SettingsOrg:
        return t("nav.organizationSettings");
    }
  })();
  useDocumentTitle(pageTitle(page, "SandCrew"));
}
