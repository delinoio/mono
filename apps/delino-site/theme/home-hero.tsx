// SPDX-License-Identifier: Apache-2.0 AND MIT
// Adapted from the Rspress 2.1.6 HomeHero.
// Copyright (c) 2023-present Bytedance, Inc. and its affiliates.
// See ../i18n/RSPRESS-LICENSE.
//
// Workaround: the Rspress 2.1.6 stock `HomeHero` renders the hero headline
// (`hero.text`) as a `div`, so the home page has no page-level heading, and it
// offers no option for the element. This copy renders the headline as the one
// `h1` of the page and keeps the stock class names, so the stock styles apply.
// The lines of a multi-line headline are blocks inside that heading.
// Scope: delino-site only.
// Remove when the pinned `@rspress/core` renders the headline as a heading.
import { normalizeImagePath, useFrontmatter } from "@rspress/core/runtime";
import { Button, Link } from "@rspress/core/theme";
import {
  renderHtmlOrText,
  type HomeHero as BaseHomeHero,
} from "@rspress/core/theme-original";
import type { ComponentProps } from "react";
import "@rspress/core/dist/theme/components/HomeHero/index.css";

function joinSources(field: string | string[] | undefined) {
  const sources = (Array.isArray(field) ? field : [field])
    .filter(Boolean)
    .join(", ");
  return sources || undefined;
}

export function HomeHero({
  beforeHeroActions,
  afterHeroActions,
  image,
}: ComponentProps<typeof BaseHomeHero>) {
  const { frontmatter } = useFrontmatter();
  const hero = frontmatter?.hero;
  const badge = hero?.badge;
  const headline = hero?.text?.toString().split(/\n/g).filter(Boolean) ?? [];
  const imageSource =
    typeof hero?.image?.src === "string"
      ? { light: hero.image.src, dark: hero.image.src }
      : (hero?.image?.src ?? { light: "", dark: "" });
  const hasImage = hero?.image !== undefined || image !== undefined;

  return (
    <div className={`rp-home-hero${hasImage ? "" : " rp-home-hero--no-image"}`}>
      <div className="rp-home-hero__container">
        {badge &&
          (typeof badge === "string" ? (
            <div className="rp-home-hero__badge">{badge}</div>
          ) : badge.link ? (
            <Link href={badge.link} className="rp-home-hero__badge">
              {badge.text}
            </Link>
          ) : (
            <div className="rp-home-hero__badge">{badge.text}</div>
          ))}
        <div className="rp-home-hero__content">
          <div className="rp-home-hero__title">
            <span
              className="rp-home-hero__title-brand"
              {...renderHtmlOrText(hero?.name)}
            />
          </div>
          {headline.length > 0 && (
            <h1 className="rp-home-hero__subtitle">
              {headline.map((line) => (
                <span key={line} {...renderHtmlOrText(line)} />
              ))}
            </h1>
          )}
        </div>
        <p
          className="rp-home-hero__tagline"
          {...renderHtmlOrText(hero?.tagline)}
        />
        {beforeHeroActions}
        <div className="rp-home-hero__actions">
          {hero?.actions?.map((action) => (
            <Button
              type="a"
              key={action.link}
              href={action.link}
              theme={action.theme}
              className="rp-home-hero__action"
              {...renderHtmlOrText(action.text)}
            />
          ))}
        </div>
        {afterHeroActions}
      </div>
      {image ? (
        <div className="rp-home-hero__image">{image}</div>
      ) : hero?.image ? (
        <div className="rp-home-hero__image">
          {(["light", "dark"] as const).map((appearance) => (
            <img
              key={appearance}
              src={normalizeImagePath(imageSource[appearance])}
              alt={hero.image?.alt}
              srcSet={joinSources(hero.image?.srcset)}
              sizes={joinSources(hero.image?.sizes)}
              width={375}
              height={375}
              className={`rp-home-hero__image-img rp-home-hero__image-img--${appearance}`}
            />
          ))}
        </div>
      ) : null}
    </div>
  );
}
