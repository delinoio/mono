// SPDX-License-Identifier: Apache-2.0
import { t, useLanguage } from "./i18n";
import { LanguageSelect } from "./language";
import { getHost } from "./operations";

export function Brand({ compact = false }: { compact?: boolean }) {
  return (
    <div className="brand">
      <svg
        className="brand-mark"
        viewBox="0 0 64 64"
        width="24"
        height="24"
        aria-hidden="true"
      >
        <use href="#mark" />
      </svg>
      <span className="brand-wordmark">Delino</span>
      <span className="brand-divider" aria-hidden="true">
        /
      </span>
      <span className="brand-product">Gateway</span>
      {!compact && (
        <span className="brand-tag">
          {getHost() ? t("signIn.cloud") : t("signIn.selfHosted")}
        </span>
      )}
    </div>
  );
}

export function SignInTopBar() {
  useLanguage();
  return (
    <header className="topbar topbar-minimal">
      <div className="topbar-left">
        <Brand />
      </div>
      <div className="topbar-controls">
        <LanguageSelect />
        {!getHost() && <span className="topbar-meta">Apache-2.0</span>}
      </div>
    </header>
  );
}

export function SignInCapabilities() {
  return (
    <div
      className="entry-capabilities"
      aria-label={t("signIn.gatewayHighlights")}
    >
      <span className="welcome-chip">{t("signIn.localCredentials")}</span>
      <span className="welcome-chip">{t("signIn.budgetGuardrails")}</span>
      <span className="welcome-chip">{t("signIn.zeroPromptStorage")}</span>
    </div>
  );
}
