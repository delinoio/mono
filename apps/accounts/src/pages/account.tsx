// SPDX-License-Identifier: Apache-2.0
import { Page } from "../components/shell.tsx";
import { AccountSection } from "../router.tsx";
import { ConnectionsSection } from "./account/connections.tsx";
import { DangerSection } from "./account/danger.tsx";
import { PreferencesSection } from "./account/preferences.tsx";
import { ProfileSection } from "./account/profile.tsx";
import { SecuritySection } from "./account/security.tsx";
import { SessionsSection } from "./account/sessions.tsx";

/** Route `account`: Unified Delino Account management center. */
export function AccountPage({ section }: { section: AccountSection }) {
  return (
    <Page showSidebar>
      {section === AccountSection.Profile ? <ProfileSection /> : null}
      {section === AccountSection.Security ? <SecuritySection /> : null}
      {section === AccountSection.Sessions ? <SessionsSection /> : null}
      {section === AccountSection.Connections ? <ConnectionsSection /> : null}
      {section === AccountSection.Preferences ? <PreferencesSection /> : null}
      {section === AccountSection.Danger ? <DangerSection /> : null}
    </Page>
  );
}
