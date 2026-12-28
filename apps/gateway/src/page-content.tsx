// SPDX-License-Identifier: Apache-2.0
import { PoliciesPage, VirtualKeysPage } from "./pages/access-policy";
import { AccountsPage } from "./pages/accounts";
import { AccessPage, ConfigurationPage } from "./pages/admin";
import {
  AgentRunsPage,
  HealthPage,
  RequestsPage,
  UsagePage,
} from "./pages/observability";
import { OverviewPage } from "./pages/overview";
import {
  AliasesPage,
  ModelsPage,
  ProviderKeysPage,
  ProvidersPage,
} from "./pages/routing";
import { getHost } from "./operations";
import type { PageContext } from "./pages/types";

export function PageContent(ctx: PageContext) {
  switch (ctx.page) {
    case "Overview":
      return <OverviewPage {...ctx} />;
    case "Providers":
      return <ProvidersPage {...ctx} />;
    case "Provider keys":
      return <ProviderKeysPage {...ctx} />;
    case "Accounts":
      return <AccountsPage {...ctx} />;
    case "Models":
      return <ModelsPage {...ctx} />;
    case "Aliases":
      return <AliasesPage {...ctx} />;
    case "Virtual keys":
      return <VirtualKeysPage {...ctx} />;
    case "Policies":
      return <PoliciesPage {...ctx} />;
    case "Usage":
      return <UsagePage {...ctx} />;
    case "Requests":
      return <RequestsPage {...ctx} />;
    case "Agent runs":
      return <AgentRunsPage {...ctx} />;
    case "Health":
      return <HealthPage {...ctx} />;
    case "Access":
      return <AccessPage {...ctx} />;
    case "Configuration":
      return <ConfigurationPage {...ctx} />;
    case "Installations":
      return getHost()?.installations(ctx.refresh);
  }
}
