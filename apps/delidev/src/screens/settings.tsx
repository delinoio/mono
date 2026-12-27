// SPDX-License-Identifier: Apache-2.0
import { useQuery } from "@tanstack/react-query";
import { Banner, BannerVariant } from "delino-ui/banner";
import { PageHeader } from "delino-ui/page-header";
import {
  SegmentedControl,
  SegmentedControlItem,
} from "delino-ui/segmented-control";
import { Select, SelectOption } from "delino-ui/select";
import { Skeleton } from "delino-ui/skeleton";
import { useState } from "react";
import { loadAppInfo, PlatformFamily, WebviewRuntime } from "../app-info.ts";
import { useI18n } from "../i18n.ts";
import { createLatestSelection } from "../latest-selection.ts";
import { ThemePreference, useThemePreference } from "../theme.ts";
import { Facts, SectionCard } from "../ui/screen.tsx";
import { useWorkspace } from "../workspace-context.tsx";
import { TelemetrySettings } from "./consent.tsx";
import { AllowedFoldersCard } from "./local-agents.tsx";

export function SettingsScreen() {
  const { t } = useI18n();
  const workspace = useWorkspace();
  const { theme, setTheme } = useThemePreference();

  return (
    <div className="section-stack">
      <PageHeader title={t("settings.title")} />
      <SectionCard title={t("settings.general")}>
        <div className="settings-general-grid">
          <div className="settings-language">
            <LanguageSelect />
          </div>
          <div className="settings-theme">
            <span className="dui-text-field-label">{t("settings.theme")}</span>
            <SegmentedControl
              aria-label={t("settings.theme")}
              value={theme}
              onValueChange={(value) => {
                if (value) setTheme(value as ThemePreference);
              }}
            >
              <SegmentedControlItem value={ThemePreference.System}>
                {t("settings.theme.system")}
              </SegmentedControlItem>
              <SegmentedControlItem value={ThemePreference.Light}>
                {t("settings.theme.light")}
              </SegmentedControlItem>
              <SegmentedControlItem value={ThemePreference.Dark}>
                {t("settings.theme.dark")}
              </SegmentedControlItem>
            </SegmentedControl>
          </div>
        </div>
      </SectionCard>
      {workspace.isDesktop ? <AllowedFoldersCard /> : null}
      <SectionCard title={t("settings.privacy")}>
        <TelemetrySettings />
      </SectionCard>
      <SectionCard title={t("settings.about")}>
        <About />
      </SectionCard>
    </div>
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
  if (info.isLoading) {
    return (
      <div className="loading-stack" aria-busy="true">
        <span className="sr-only">{t("appInfo.loading")}</span>
        <Skeleton width="45%" height="16px" />
        <Skeleton width="65%" height="16px" />
      </div>
    );
  }
  if (!info.data) {
    return (
      <Banner variant={BannerVariant.Danger} role="alert">
        {t("appInfo.failed")}
      </Banner>
    );
  }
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
