// SPDX-License-Identifier: Apache-2.0
import { useQuery } from "@tanstack/react-query";
import { Select, SelectOption } from "delino-ui/select";
import { type ComponentType, useState } from "react";
import { loadAppInfo, PlatformFamily, WebviewRuntime } from "../app-info.ts";
import { useI18n } from "../i18n.ts";
import { createLatestSelection } from "../latest-selection.ts";
import { ToolId, tools } from "../tools.ts";
import { Facts, Screen, Section, Subsection } from "../ui/screen.tsx";
import { TelemetrySettings } from "./consent.tsx";
import { RelaySettings } from "./relay-settings.tsx";
import { SyncSettings } from "./sync-settings.tsx";

export function SettingsScreen() {
  const { t } = useI18n();
  return (
    <Screen title={t("settings.title")} back={{ to: "#/", narrowOnly: true }}>
      <Section title={t("settings.general")}>
        <LanguageSelect />
      </Section>
      <Section title={t("settings.privacy")}>
        <TelemetrySettings />
      </Section>
      {tools.map(({ id, name }) => {
        const Settings = toolSettings[id];
        return (
          <Section key={id} title={name}>
            <Settings />
          </Section>
        );
      })}
      <Section title={t("settings.about")}>
        <About />
      </Section>
    </Screen>
  );
}

/** The settings that only one tool uses. */
const toolSettings: Record<ToolId, ComponentType> = {
  [ToolId.AnyDash]: AnyDashSettings,
};

function AnyDashSettings() {
  const { t } = useI18n();
  return (
    <>
      <Subsection title={t("sync.title")}>
        <SyncSettings />
      </Subsection>
      <Subsection title={t("notify.title")}>
        <RelaySettings />
      </Subsection>
    </>
  );
}

function LanguageSelect() {
  const { lang, locales, pendingLanguage, setLanguage, t } = useI18n();
  const [select] = useState(createLatestSelection);
  const [failed, setFailed] = useState(false);
  return (
    <Select
      label={t("app.language")}
      value={pendingLanguage ?? lang}
      error={failed ? t("app.languageFailed") : undefined}
      onValueChange={(selected) => {
        if (selected === null) return;
        setFailed(false);
        select(setLanguage(selected), (error) => {
          // The active language stays; the catalog of the selected one did
          // not load.
          console.error("language_selection_failed", { lang: selected, error });
          setFailed(true);
        });
      }}
    >
      {locales.map((locale) => (
        <SelectOption
          key={locale.lang}
          value={locale.lang}
          label={locale.label}
          lang={locale.lang}
        >
          {locale.label}
        </SelectOption>
      ))}
    </Select>
  );
}

function About() {
  const { t } = useI18n();
  const info = useQuery({
    queryKey: ["app-info"],
    queryFn: loadAppInfo,
    staleTime: Number.POSITIVE_INFINITY,
  });
  if (info.isLoading) return <p aria-busy="true">{t("appInfo.loading")}</p>;
  if (!info.data) return <p role="alert">{t("appInfo.failed")}</p>;
  const { version, runtime, platform, os } = info.data;
  return (
    <Facts
      items={[
        [t("appInfo.version"), version],
        [
          t("appInfo.runtime"),
          runtime === WebviewRuntime.Cef ? t("runtime.cef") : t("runtime.wry"),
        ],
        [
          t("appInfo.platform"),
          t("appInfo.platformValue", {
            platform:
              platform === PlatformFamily.Desktop
                ? t("platform.desktop")
                : t("platform.mobile"),
            os,
          }),
        ],
      ]}
    />
  );
}
