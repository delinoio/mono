// SPDX-License-Identifier: Apache-2.0
import { beforeEach } from "@e2e-dev/web";
import { expect } from "e2e";
import { MOCK_IDS } from "../../../../packages/console-ownsand/src/mock/mock-api.ts";
import { useModuleFixture } from "../mock/module.ts";

export const mockOrgPath = `/orgs/${MOCK_IDS.acme}`;
export const mockBillingPath = `${mockOrgPath}/settings?tab=billing`;

// Only the standalone mock has local billing dialogs. The shared Console
// sends owners to Delino Accounts.
export function useBillingDialogFixture() {
  useModuleFixture("ownsand");
  beforeEach(async ({ app, screen }) => {
    await app.open("/");
    await screen.getByRole("button", "Sign in with Delino").tap();
    await expect(
      screen.getByRole("heading", "Organizations", { level: 1 }),
    ).toBeVisible();
  });
}
