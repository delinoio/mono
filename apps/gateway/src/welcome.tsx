// SPDX-License-Identifier: Apache-2.0
import { useId } from "react";
import { t, useLanguage } from "./i18n";
import { LanguageSelect } from "./language";
import { getHost } from "./operations";

export function Brand({ compact = false }: { compact?: boolean }) {
  const uid = useId().replace(/:/g, "");
  const id = (suffix: string) => `gw-logo-${uid}-${suffix}`;
  return (
    <div className="brand">
      <svg
        className="brand-mark"
        viewBox="0 0 512 512"
        width="24"
        height="24"
        fill="none"
        aria-hidden="true"
      >
        <defs>
          <linearGradient
            id={id("a")}
            x1="145"
            y1="395"
            x2="365"
            y2="115"
            gradientUnits="userSpaceOnUse"
          >
            <stop offset="0%" stopColor="#0B22DC" />
            <stop offset="46%" stopColor="#1766F2" />
            <stop offset="78%" stopColor="#00DFC2" />
            <stop offset="100%" stopColor="#00EEB6" />
          </linearGradient>
          <linearGradient
            id={id("ar")}
            x1="340"
            y1="150"
            x2="340"
            y2="410"
            gradientUnits="userSpaceOnUse"
          >
            <stop offset="0%" stopColor="#00E8B6" />
            <stop offset="55%" stopColor="#06B8DF" />
            <stop offset="100%" stopColor="#186CF2" />
          </linearGradient>
          <linearGradient
            id={id("f")}
            x1="145"
            y1="190"
            x2="320"
            y2="145"
            gradientUnits="userSpaceOnUse"
          >
            <stop offset="0%" stopColor="#0824BE" />
            <stop offset="100%" stopColor="#0F4BE2" />
          </linearGradient>
          <linearGradient
            id={id("w")}
            x1="66"
            y1="262"
            x2="446"
            y2="286"
            gradientUnits="userSpaceOnUse"
          >
            <stop offset="0%" stopColor="#F8C862" />
            <stop offset="46%" stopColor="#FA8266" />
            <stop offset="100%" stopColor="#F2387B" />
          </linearGradient>
          <mask id={id("wm")}>
            <rect width="512" height="512" fill="white" />
            <rect x="129" y="150" width="86" height="270" fill="black" />
          </mask>
          <mask id={id("am")}>
            <rect width="512" height="512" fill="white" />
            <path
              d="M266 278C310 310 362 314 420 284"
              stroke="black"
              strokeWidth="78"
              strokeLinecap="round"
            />
          </mask>
          <clipPath id={id("ac")}>
            <path d="M172 410C154.3 410 140 395.7 140 378V218C140 153.9 191.9 102 256 102C320.1 102 372 153.9 372 218V378C372 395.7 357.7 410 340 410C322.3 410 308 395.7 308 378V218C308 189.3 284.7 166 256 166C227.3 166 204 189.3 204 218V378C204 395.7 189.7 410 172 410Z" />
          </clipPath>
        </defs>
        <path
          mask={`url(#${id("wm")})`}
          d="M92 260C148 214 198 220 248 264C298 308 354 316 420 284"
          stroke={`url(#${id("w")})`}
          strokeWidth="56"
          strokeLinecap="round"
        />
        <g mask={`url(#${id("am")})`}>
          <g clipPath={`url(#${id("ac")})`}>
            <rect
              x="140"
              y="102"
              width="232"
              height="308"
              fill={`url(#${id("a")})`}
            />
            <rect
              x="295"
              y="180"
              width="82"
              height="232"
              fill={`url(#${id("ar")})`}
            />
            <path
              d="M140 236C140 162 192 122 252 128C294 132 314 166 308 212C296 178 278 166 256 166C227 166 204 189 204 218V386H140V236Z"
              fill={`url(#${id("f")})`}
              opacity="0.52"
            />
          </g>
        </g>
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
