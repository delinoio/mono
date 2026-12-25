// SPDX-License-Identifier: Apache-2.0
import { useI18n } from "../i18n.ts";
import { hrefOf, Link } from "../router.tsx";
import { tools } from "../tools.ts";
import { Screen, Section, SettingsLink } from "../ui/screen.tsx";

/** Lists the tools. It reads no data of a tool. */
export function HomeScreen() {
  const { t } = useI18n();
  return (
    <Screen title="DeliDev" actions={<SettingsLink />}>
      <Section title={t("home.tools")}>
        <ul className="tools" aria-label={t("home.tools")}>
          {tools.map(({ id, name, summary }) => (
            <li key={id}>
              <Link to={hrefOf(id)} className="tool">
                <span className="row-title">{name}</span>
                <span className="row-detail">{t(summary)}</span>
              </Link>
            </li>
          ))}
        </ul>
      </Section>
    </Screen>
  );
}
