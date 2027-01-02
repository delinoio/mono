// SPDX-License-Identifier: Apache-2.0
import { useI18n, useLang } from "@rspress/core/runtime";
import { Link } from "@rspress/core/theme";
import { localizeInternalHref } from "./cross-site-link";
import "./site-sections.css";

type CatalogI18n = Record<string, string>;

export function LinoSpotlight() {
  const t = useI18n<CatalogI18n>();
  const lang = useLang();
  const linoHref = localizeInternalHref("/lino", lang);

  return (
    <section
      className="site-band site-band--spotlight"
      aria-labelledby="site-lino-heading"
    >
      <div className="site-spotlight">
        <span className="site-badge">{t("home.lino.badge")}</span>
        <h2 id="site-lino-heading" className="site-spotlight__title">
          Lino
        </h2>
        <p className="site-spotlight__summary">{t("home.lino.summary")}</p>
        <ul className="site-spotlight__points">
          <li>{t("home.lino.point1")}</li>
          <li>{t("home.lino.point2")}</li>
          <li>{t("home.lino.point3")}</li>
        </ul>
        <div className="site-spotlight__actions">
          <Link href={linoHref} className="site-inline-link">
            {t("home.lino.cta")} <span aria-hidden="true">→</span>
          </Link>
        </div>
      </div>
    </section>
  );
}

export function DevelopersSectionHeader() {
  const t = useI18n<CatalogI18n>();
  const lang = useLang();
  const developersHref = localizeInternalHref("/developers", lang);

  return (
    <div className="site-band site-band--dev-header">
      <div className="site-section-header">
        <p className="site-section-eyebrow">{t("home.developers.heading")}</p>
        <Link href={developersHref} className="site-inline-link">
          {t("home.developers.cta")} <span aria-hidden="true">→</span>
        </Link>
      </div>
    </div>
  );
}

export function WhyDelino() {
  const t = useI18n<CatalogI18n>();
  const lang = useLang();

  return (
    <section
      className="site-band site-band--why"
      aria-labelledby="site-why-heading"
    >
      <div className="site-why">
        <div className="site-section-header">
          <h2 id="site-why-heading" className="site-why__heading">
            {t("home.why.heading")}
          </h2>
          <div className="site-why__links">
            <Link
              href={localizeInternalHref("/privacy", lang)}
              className="site-inline-link"
            >
              {t("home.why.privacyCta")} <span aria-hidden="true">→</span>
            </Link>
            <Link
              href={localizeInternalHref("/about", lang)}
              className="site-inline-link"
            >
              {t("home.why.aboutCta")} <span aria-hidden="true">→</span>
            </Link>
          </div>
        </div>
        <div className="site-why__grid">
          <article className="site-why__item">
            <h3>{t("home.why.hardware.title")}</h3>
            <p>{t("home.why.hardware.body")}</p>
          </article>
          <article className="site-why__item">
            <h3>{t("home.why.boundaries.title")}</h3>
            <p>{t("home.why.boundaries.body")}</p>
          </article>
          <article className="site-why__item">
            <h3>{t("home.why.open.title")}</h3>
            <p>{t("home.why.open.body")}</p>
          </article>
        </div>
      </div>
    </section>
  );
}

export function LinoDesktopPreview() {
  const t = useI18n<CatalogI18n>();

  return (
    <div className="site-subpage-visual">
      <p className="site-badge">{t("lino.preview.eyebrow")}</p>
      <div
        className="site-lino-window"
        role="region"
        aria-label={t("lino.preview.windowLabel")}
      >
        <div className="site-lino-window__chrome" aria-hidden="true">
          <span className="site-lino-window__dot" />
          <span className="site-lino-window__dot" />
          <span className="site-lino-window__dot" />
        </div>
        <div className="site-lino-window__body">
          <div className="site-lino-window__sidebar" aria-hidden="true">
            <span className="site-lino-window__nav-item">
              {t("lino.preview.navChat")}
            </span>
            <span className="site-lino-window__nav-item">
              {t("lino.preview.navMemories")}
            </span>
            <span className="site-lino-window__nav-item">
              {t("lino.preview.navTasks")}
            </span>
            <span className="site-lino-window__nav-item site-lino-window__nav-item--active">
              {t("lino.preview.navBriefing")}
            </span>
            <span className="site-lino-window__nav-item">
              {t("lino.preview.navComputer")}
            </span>
          </div>
          <div className="site-lino-window__content">
            <p className="site-lino-window__caption">Lino Desktop</p>
            <p className="site-lino-window__title">
              {t("lino.preview.briefingTitle")}
            </p>
            <ul className="site-lino-window__list">
              <li>{t("lino.preview.item1")}</li>
              <li>{t("lino.preview.item2")}</li>
            </ul>
            <div className="site-lino-window__evidence">
              <p className="site-lino-window__evidence-label">
                {t("lino.preview.evidenceLabel")}
              </p>
              <div className="site-lino-window__chips">
                <span className="site-lino-window__chip">
                  {t("lino.preview.evidence1")}
                </span>
                <span className="site-lino-window__chip">
                  {t("lino.preview.evidence2")}
                </span>
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}

export function DevelopersStackDiagram() {
  const t = useI18n<CatalogI18n>();
  const groups = [
    {
      label: "developers.stack.automation",
      tools: [
        ["SandCrew", "developers.stack.sandcrewSub"],
        ["SandFlow", "developers.stack.sandflowSub"],
      ],
    },
    {
      label: "developers.stack.clients",
      tools: [
        ["Delino Console", "developers.stack.consoleSub"],
        ["DeliDev", "developers.stack.delidevSub"],
        ["Delino CLI", "developers.stack.cliSub"],
      ],
    },
    {
      label: "developers.stack.standalone",
      tools: [
        ["Delino Gateway", "developers.stack.gatewaySub"],
        ["BYOA by Delino", "developers.stack.byoaSub"],
      ],
    },
  ] as const;

  return (
    <div className="site-subpage-visual">
      <p className="site-badge">{t("developers.stack.eyebrow")}</p>
      <div
        className="site-stack-card"
        role="region"
        aria-label={t("developers.stack.heading")}
      >
        <p className="site-stack-card__title">
          {t("developers.stack.heading")}
        </p>
        <div className="site-stack-card__layout">
          <div className="site-stack-card__chain">
            <div className="site-stack-node">
              <span className="site-stack-node__name">
                {t("developers.stack.hardware")}
              </span>
              <span className="site-stack-node__sub">
                {t("developers.stack.hardwareSub")}
              </span>
            </div>
            <span className="site-stack-arrow" aria-hidden="true">
              →
            </span>
            <div className="site-stack-node">
              <span className="site-stack-node__name">OwnSand</span>
              <span className="site-stack-node__sub">
                {t("developers.stack.ownsandSub")}
              </span>
            </div>
            <span className="site-stack-arrow" aria-hidden="true">
              →
            </span>
            <div className="site-stack-node">
              <span className="site-stack-node__name">SandRun</span>
              <span className="site-stack-node__sub">
                {t("developers.stack.sandrunSub")}
              </span>
            </div>
          </div>
          {groups.map(({ label, tools }) => (
            <div key={label}>
              <p className="site-stack-card__group-label">{t(label)}</p>
              <div className="site-stack-card__nodes">
                {tools.map(([name, description]) => (
                  <div key={name} className="site-stack-node">
                    <span className="site-stack-node__name">{name}</span>
                    <span className="site-stack-node__sub">
                      {t(description)}
                    </span>
                  </div>
                ))}
              </div>
            </div>
          ))}
        </div>
      </div>
    </div>
  );
}

export function SiteFooter() {
  const t = useI18n<CatalogI18n>();
  const lang = useLang();

  return (
    <footer className="site-footer">
      <div className="site-footer__inner">
        <p className="site-footer__copy">{t("footer.copyright")}</p>
        <nav className="site-footer__links" aria-label={t("footer.navLabel")}>
          <Link href={localizeInternalHref("/lino", lang)}>Lino</Link>
          <Link href={localizeInternalHref("/developers", lang)}>
            {t("nav.developers")}
          </Link>
          <Link href={localizeInternalHref("/privacy", lang)}>
            {t("nav.privacy")}
          </Link>
          <Link href={localizeInternalHref("/about", lang)}>
            {t("nav.about")}
          </Link>
          <Link href="https://docs.delino.io">{t("nav.docs")}</Link>
          <Link href="https://console.delino.io">Delino Console</Link>
          <Link href="https://accounts.delino.io">{t("footer.accounts")}</Link>
          <Link href="https://github.com/delinoio">GitHub</Link>
          <a href="mailto:support@delino.io">{t("footer.support")}</a>
        </nav>
      </div>
    </footer>
  );
}
