// SPDX-License-Identifier: Apache-2.0
import { ACCOUNT_SECTIONS, BILLING_SECTIONS } from "./components/shell.tsx";
import { type Route, RouteId } from "./router.tsx";
import type { MessageKey } from "./text.ts";

function sectionTitle<Id extends string>(
  sections: readonly { id: Id; title: MessageKey }[],
  id: Id,
): MessageKey {
  const section = sections.find((item) => item.id === id);
  if (section === undefined) {
    throw new Error(`No section title for ${id}`);
  }
  return section.title;
}

/** The catalog key of the active section named in the browser tab title. */
export function documentTitleKey(route: Route): MessageKey {
  switch (route.id) {
    case RouteId.Home:
      return "nav.home";
    case RouteId.Account:
      return sectionTitle(ACCOUNT_SECTIONS, route.section);
    case RouteId.Billing:
      return "billingAccounts.title";
    case RouteId.BillingAccount:
      return sectionTitle(BILLING_SECTIONS, route.section);
    case RouteId.BillingInvitation:
      return "invitation.missing.title";
    case RouteId.Callback:
      return "auth.signingIn";
    case RouteId.NotFound:
      return "notFound.title";
  }
}
